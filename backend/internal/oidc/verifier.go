package oidc

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math"
	"math/big"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The defaults and bounds of a Verifier.
const (
	// DefaultSkew is how far the clock of the provider may differ from ours (the times of a token are judged with it).
	DefaultSkew = time.Minute
	// MaxSkew is the most the operator may allow.
	MaxSkew = 5 * time.Minute
	// DefaultKeyTTL is how long a key set is trusted before it is read again.
	DefaultKeyTTL = time.Hour
	// DefaultMinRefresh is the shortest time between two reads of the documents of the provider, whatever asks for them: a token that names a
	// key we do not have makes one read, and a hundred such tokens in a minute make the same one.
	DefaultMinRefresh = time.Minute
	// maxStale is how long the last key set is still used when the provider cannot be reached to read it again.
	maxStale = 24 * time.Hour
	// discoveryTTL is how long the address of the key set is kept.
	discoveryTTL = 24 * time.Hour
	// maxTokenBytes is the longest token that is looked at.
	maxTokenBytes = 32 << 10
	maxDocument   = 1 << 20
	// maxGroups is how many groups of a token are read.
	maxGroups = 1024
)

// Config is what a Verifier needs.
type Config struct {
	// Issuer is the issuer of the provider, exactly as its tokens carry it in iss: an absolute address with no query and no fragment. The
	// discovery document is read from it, and says the same.
	Issuer string
	// Audience is the one value that a token of this API carries in aud. It names this API and not the web page (not its client id), so
	// that a token the provider made for another party is not taken here.
	Audience string
	// GroupsClaim, UsernameClaim and NameClaim name the claims read: the groups of a person (a list or one text; a path like a.b reaches inside
	// an object), their user name and their display name. The defaults are groups, preferred_username and name.
	GroupsClaim, UsernameClaim, NameClaim string
	Fetcher                               Fetcher
	Clock                                 kernel.Clock
	Log                                   *slog.Logger
	// Skew, KeyTTL and MinRefresh take their defaults when zero.
	Skew, KeyTTL, MinRefresh time.Duration
}

// Claims is what a verified token says about a person.
type Claims struct {
	Issuer, Subject, Username, DisplayName string
	Groups                                 []string
	ExpiresAt                              time.Time
}

// Verifier checks the access tokens of one provider. It is safe for concurrent use.
type Verifier struct {
	cfg Config
	// fetchMu lets one read of the provider's documents go at a time; the others wait for it and use what it found.
	fetchMu sync.Mutex
	mu      sync.Mutex // guards what follows
	set     keySet
	jwksURI string
	foundAt time.Time
	tried   time.Time
	lastErr error
}

type keySet struct {
	keys []verifyingKey
	at   time.Time
}

// New checks the configuration and makes the Verifier. It asks the provider nothing: the documents are read at the first token, so a
// provider that is down when the server starts does not keep the server (and the tokens of its service accounts) from starting.
func New(cfg Config) (*Verifier, error) {
	if cfg.Fetcher == nil || cfg.Clock == nil || cfg.Log == nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the verifier needs a fetcher, a clock and a log")
	}
	if err := checkAddress("the issuer", cfg.Issuer, false); err != nil {
		return nil, err
	}
	if cfg.Audience == "" || len(cfg.Audience) > 256 {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the audience is the name of this API in the tokens of the provider, at most 256 characters")
	}
	if err := cfg.withDefaults(); err != nil {
		return nil, err
	}
	return &Verifier{cfg: cfg}, nil
}

// withDefaults fills the names of the claims and the times that were left out, and refuses a time that cannot be.
func (c *Config) withDefaults() error {
	for claim, def := range map[*string]string{&c.GroupsClaim: "groups", &c.UsernameClaim: "preferred_username", &c.NameClaim: "name"} {
		if *claim == "" {
			*claim = def
		}
	}
	for _, d := range []struct {
		v    *time.Duration
		def  time.Duration
		what string
	}{{&c.Skew, DefaultSkew, "the clock skew"}, {&c.KeyTTL, DefaultKeyTTL, "the lifetime of the keys"}, {&c.MinRefresh, DefaultMinRefresh, "the time between two reads of the provider"}} {
		if *d.v < 0 {
			return kernel.Errorf(kernel.CodeInvalidValue, "%s is not negative", d.what)
		}
		if *d.v == 0 {
			*d.v = d.def
		}
	}
	if c.Skew > MaxSkew {
		return kernel.Errorf(kernel.CodeInvalidValue, "the clock skew is %s at most", MaxSkew)
	}
	return nil
}

// checkAddress says whether text is an absolute http or https address with a host, with no user information and no fragment (and no query, unless it is allowed).
func checkAddress(what, text string, allowQuery bool) error {
	u, err := url.Parse(text)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (u.RawQuery != "" && !allowQuery) || u.Fragment != "" || u.Opaque != "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "%s is an absolute address such as https://id.example.test (a host, no user information, query or fragment)", what)
	}
	return nil
}

// refuse is the refusal of a token for a reason that names the check and never a value of the token.
func refuse(reason string) error {
	return kernel.Errorf(access.CodeTokenInvalid, "the token is refused: %s", reason)
}

// Verify checks a token and returns what it says. A refusal carries access.CodeTokenInvalid or access.CodeTokenExpired; a provider that
// cannot be asked carries CodeUnavailable. The log says why a token was refused, with no part of the token but the name of its key.
func (v *Verifier) Verify(ctx context.Context, raw string) (Claims, error) {
	claims, kid, err := v.verify(ctx, raw)
	if err != nil && kernel.CodeOf(err) != access.CodeTokenExpired && kernel.CodeOf(err) != CodeUnavailable {
		v.cfg.Log.Warn("a token of the identity provider is refused", "reason", err.Error(), "key_id", clip(kid, 64))
	}
	return claims, err
}

func (v *Verifier) verify(ctx context.Context, raw string) (Claims, string, error) {
	if len(raw) > maxTokenBytes {
		return Claims{}, "", refuse("longer than the limit")
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return Claims{}, "", refuse("not a signed token")
	}
	h, err := readHeader(parts[0])
	if err != nil {
		return Claims{}, h.Kid, err
	}
	sig, err := decodePart(parts[2])
	if err != nil || len(sig) == 0 {
		return Claims{}, h.Kid, refuse("the signature is not encoded as it should be")
	}
	pub, err := v.keyFor(ctx, h.Kid, h.Alg)
	if err != nil {
		return Claims{}, h.Kid, err
	}
	if !signatureOK(h.Alg, pub, []byte(parts[0]+"."+parts[1]), sig) {
		return Claims{}, h.Kid, refuse("the signature does not match")
	}
	body, err := decodePart(parts[1])
	if err != nil {
		return Claims{}, h.Kid, refuse("the claims are not encoded as they should be")
	}
	claims, err := v.claimsOf(body)
	return claims, h.Kid, err
}

// header is the part of the header of a token that is judged.
type header struct {
	Alg  string          `json:"alg"`
	Kid  string          `json:"kid"`
	Typ  string          `json:"typ"`
	Crit json.RawMessage `json:"crit"`
}

// readHeader reads the header and refuses an algorithm that is not on the list, an extension that must be understood, and a type that is not
// that of an access token. The Kid it returns is the name of the key the token says, for the log.
func readHeader(part string) (header, error) {
	head, err := decodePart(part)
	if err != nil {
		return header{}, refuse("the header is not encoded as it should be")
	}
	var h header
	if json.Unmarshal(head, &h) != nil {
		return header{}, refuse("the header is not JSON")
	}
	switch {
	case h.Alg != AlgRS256 && h.Alg != AlgES256:
		return h, refuse("the algorithm is not one that is taken")
	case len(h.Crit) > 0 && string(h.Crit) != "null":
		return h, refuse("the header has a critical extension, which is not understood")
	case h.Typ != "" && !okType(h.Typ):
		return h, refuse("the type is not that of an access token")
	}
	return h, nil
}

func okType(typ string) bool {
	t := strings.ToLower(strings.TrimPrefix(strings.ToLower(typ), "application/"))
	return t == "jwt" || t == "at+jwt"
}

// decodePart reads a part of a token: base64url with no padding, as the standard says.
func decodePart(s string) ([]byte, error) { return base64.RawURLEncoding.Strict().DecodeString(s) }

func signatureOK(alg string, pub crypto.PublicKey, signed, sig []byte) bool {
	sum := sha256.Sum256(signed)
	switch key := pub.(type) {
	case *rsa.PublicKey:
		return alg == AlgRS256 && rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) == nil
	case *ecdsa.PublicKey:
		if alg != AlgES256 || len(sig) != 64 {
			return false
		}
		r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(key, sum[:], r, s)
	}
	return false
}

// claimsOf judges the claims of a token whose signature is good.
func (v *Verifier) claimsOf(body []byte) (Claims, error) {
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&m) != nil || m == nil {
		return Claims{}, refuse("the claims are not a JSON object")
	}
	if iss, _ := m["iss"].(string); iss != v.cfg.Issuer {
		return Claims{}, refuse("the issuer is not ours")
	}
	if !audienceOK(m["aud"], v.cfg.Audience) {
		return Claims{}, refuse("the audience is not this API")
	}
	exp, err := v.checkTimes(m)
	if err != nil {
		return Claims{}, err
	}
	sub, _ := m["sub"].(string)
	if sub == "" || len(sub) > 255 || strings.ContainsFunc(sub, unicode.IsControl) {
		return Claims{}, refuse("its subject is missing or not usable")
	}
	return Claims{
		Issuer: v.cfg.Issuer, Subject: sub, ExpiresAt: exp,
		Username:    textClaim(m, v.cfg.UsernameClaim),
		DisplayName: textClaim(m, v.cfg.NameClaim),
		Groups:      groupsClaim(m, v.cfg.GroupsClaim),
	}, nil
}

// checkTimes judges the dates of a token against the clock, with the skew the operator allows, and returns when the token ends.
func (v *Verifier) checkTimes(m map[string]any) (time.Time, error) {
	now, skew := v.cfg.Clock.Now(), v.cfg.Skew
	exp, ok := dateOf(m["exp"])
	if !ok {
		return time.Time{}, refuse("it has no expiry")
	}
	if !now.Before(exp.Add(skew)) {
		return time.Time{}, kernel.Errorf(access.CodeTokenExpired, "the token has expired")
	}
	if raw, has := m["nbf"]; has {
		if nbf, ok := dateOf(raw); !ok || now.Add(skew).Before(nbf) {
			return time.Time{}, refuse("it is not valid yet")
		}
	}
	if raw, has := m["iat"]; has {
		if iat, ok := dateOf(raw); !ok || now.Add(skew).Before(iat) {
			return time.Time{}, refuse("it was issued in the future")
		}
	}
	return exp, nil
}

func audienceOK(aud any, want string) bool {
	switch a := aud.(type) {
	case string:
		return a == want
	case []any:
		for _, item := range a {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// dateOf reads a NumericDate: seconds since 1970, a whole or a decimal number.
func dateOf(v any) (time.Time, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return time.Time{}, false
	}
	f, err := n.Float64()
	if err != nil || math.IsNaN(f) || f < 0 || f > 253402300799 {
		return time.Time{}, false
	}
	return time.Unix(int64(f), 0).UTC(), true
}

// claimAt finds a claim by its name, and when no claim has that name, by a path of names joined with dots into objects.
func claimAt(m map[string]any, name string) any {
	if v, ok := m[name]; ok {
		return v
	}
	var cur any = m
	for _, part := range strings.Split(name, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		if cur, ok = obj[part]; !ok {
			return nil
		}
	}
	return cur
}

func textClaim(m map[string]any, name string) string {
	s, _ := claimAt(m, name).(string)
	return clip(s, 256)
}

func groupsClaim(m map[string]any, name string) []string {
	switch g := claimAt(m, name).(type) {
	case string:
		return []string{g}
	case []any:
		var out []string
		for _, item := range g {
			if s, ok := item.(string); ok && len(out) < maxGroups {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

// keyFor finds the key that checks a token of the algorithm and key id. A key that is not in the set read last makes one new read of the
// provider (at most one in DefaultMinRefresh whatever tokens ask), because the provider changes its keys; a provider that cannot be read
// leaves the last set in use for a day.
func (v *Verifier) keyFor(ctx context.Context, kid, alg string) (crypto.PublicKey, error) {
	now := v.cfg.Clock.Now()
	set := v.cached()
	if !set.at.IsZero() && now.Sub(set.at) < v.cfg.KeyTTL {
		if k, ok := set.pick(kid, alg); ok {
			return k, nil
		}
	}
	set, err := v.refresh(ctx, set.at)
	if len(set.keys) == 0 {
		if err == nil {
			err = kernel.Errorf(CodeUnavailable, "the identity provider published no key that this server can use")
		}
		return nil, err
	}
	if now.Sub(set.at) >= maxStale {
		return nil, kernel.Errorf(CodeUnavailable, "the keys of the identity provider are older than %s and it cannot be reached", maxStale)
	}
	if k, ok := set.pick(kid, alg); ok {
		return k, nil
	}
	return nil, refuse("no key of the provider has this key id")
}

func (v *Verifier) cached() keySet {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.set
}

// pick finds the key of a key id for an algorithm. A token with no key id is checked by the one key of its algorithm, when there is only one.
func (s keySet) pick(kid, alg string) (crypto.PublicKey, bool) {
	var found []verifyingKey
	for _, k := range s.keys {
		if k.alg == alg && (kid == "" || k.kid == kid) {
			found = append(found, k)
		}
	}
	if len(found) == 0 || (kid == "" && len(found) != 1) {
		return nil, false
	}
	return found[0].pub, true
}

// refresh reads the key set of the provider again, unless another caller did since seen (the time of the set the caller looked at) or the last
// try was less than MinRefresh ago. It gives the set to use now and the error of the read that failed, if one did.
func (v *Verifier) refresh(ctx context.Context, seen time.Time) (keySet, error) {
	v.fetchMu.Lock()
	defer v.fetchMu.Unlock()
	v.mu.Lock()
	cur, tried, lastErr := v.set, v.tried, v.lastErr
	v.mu.Unlock()
	now := v.cfg.Clock.Now()
	if !cur.at.Equal(seen) {
		return cur, nil
	}
	if !tried.IsZero() && now.Sub(tried) < v.cfg.MinRefresh {
		return cur, lastErr
	}
	v.mu.Lock()
	v.tried = now
	v.mu.Unlock()
	keys, err := v.load(ctx, now)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.lastErr = err
	if err != nil {
		v.cfg.Log.Warn("the keys of the identity provider could not be read", "reason", err.Error())
		return v.set, err
	}
	v.set = keySet{keys: keys, at: now}
	return v.set, nil
}

// load reads the discovery document, when the address of the key set is not known or is old, and the key set.
func (v *Verifier) load(ctx context.Context, now time.Time) ([]verifyingKey, error) {
	v.mu.Lock()
	uri, found := v.jwksURI, v.foundAt
	v.mu.Unlock()
	if uri == "" || now.Sub(found) >= discoveryTTL {
		body, err := v.cfg.Fetcher.Get(ctx, strings.TrimSuffix(v.cfg.Issuer, "/")+"/.well-known/openid-configuration", maxDocument)
		if err != nil {
			return nil, err
		}
		var doc struct {
			Issuer  string `json:"issuer"`
			JWKSURI string `json:"jwks_uri"`
		}
		if json.Unmarshal(body, &doc) != nil {
			return nil, kernel.Errorf(CodeUnavailable, "the discovery document is not JSON")
		}
		// the issuer the document names has to be the one we were given: a document that names another is not about this provider
		if doc.Issuer != v.cfg.Issuer {
			return nil, kernel.Errorf(CodeUnavailable, "the discovery document names another issuer")
		}
		if checkAddress("jwks_uri", doc.JWKSURI, true) != nil {
			return nil, kernel.Errorf(CodeUnavailable, "the discovery document has no usable jwks_uri")
		}
		uri = doc.JWKSURI
		v.mu.Lock()
		v.jwksURI, v.foundAt = uri, now
		v.mu.Unlock()
	}
	body, err := v.cfg.Fetcher.Get(ctx, uri, maxDocument)
	if err != nil {
		return nil, err
	}
	keys, err := parseKeySet(body)
	if err != nil {
		return nil, kernel.Errorf(CodeUnavailable, "the key set is not JSON")
	}
	if len(keys) == 0 {
		return nil, kernel.Errorf(CodeUnavailable, "the key set has no key this server can use")
	}
	return keys, nil
}
