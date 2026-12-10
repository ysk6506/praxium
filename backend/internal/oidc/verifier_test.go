package oidc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func oidWant(t *testing.T, what string, err error, code kernel.Code) {
	t.Helper()
	if err == nil || kernel.CodeOf(err) != code {
		t.Fatalf("%s: error %v, want code %s", what, err, code)
	}
}

// [REQ-160] A good token of either algorithm gives the claims the rules read.
func TestVerifyTakesAGoodTokenOfRS256AndES256(t *testing.T) {
	rk, ek := rsaKey(t, "rsa-1", 0), ecKey(t, "ec-1")
	p := newFakeIdP(t, rk, ek)
	v, _, _ := verifierFor(t, p, nil)
	for _, k := range []oidKey{rk, ek} {
		got, err := v.Verify(context.Background(), p.token(k, nil))
		if err != nil {
			t.Fatalf("%s: %v", k.kid, err)
		}
		if got.Subject != "7c1f0e52-example-subject" || got.Issuer != p.srv.URL || got.Username != "kim" || got.DisplayName != "Kim Example" || len(got.Groups) != 2 || got.Groups[0] != "example-viewers" {
			t.Fatalf("%s: claims %+v", k.kid, got)
		}
	}
	if p.disc.Load() != 1 || p.jwks.Load() != 1 {
		t.Fatalf("the documents were read %d and %d times for two tokens", p.disc.Load(), p.jwks.Load())
	}
}

// [REQ-160] Time: an expired token has its own code, the skew is allowed, nbf and iat in the future are refused.
func TestVerifyJudgesTheTimesOfAToken(t *testing.T) {
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	v, clock, _ := verifierFor(t, p, nil)
	ctx := context.Background()
	expired := p.token(k, func(c map[string]any) { c["exp"] = oidEpoch - 120 })
	_, err := v.Verify(ctx, expired)
	oidWant(t, "expired", err, access.CodeTokenExpired)
	if _, err = v.Verify(ctx, p.token(k, func(c map[string]any) { c["exp"] = oidEpoch - 30 })); err != nil {
		t.Fatalf("within the skew: %v", err)
	}
	_, err = v.Verify(ctx, p.token(k, func(c map[string]any) { c["nbf"] = oidEpoch + 600 }))
	oidWant(t, "not yet valid", err, access.CodeTokenInvalid)
	_, err = v.Verify(ctx, p.token(k, func(c map[string]any) { c["iat"] = oidEpoch + 600 }))
	oidWant(t, "issued in the future", err, access.CodeTokenInvalid)
	_, err = v.Verify(ctx, p.token(k, func(c map[string]any) { delete(c, "exp") }))
	oidWant(t, "no expiry", err, access.CodeTokenInvalid)
	_, err = v.Verify(ctx, p.token(k, func(c map[string]any) { c["exp"] = "soon" }))
	oidWant(t, "expiry that is no number", err, access.CodeTokenInvalid)
	good := p.token(k, nil)
	if _, err = v.Verify(ctx, good); err != nil {
		t.Fatal(err)
	}
	if _, err = clock.Advance(11 * time.Minute); err != nil {
		t.Fatal(err)
	}
	_, err = v.Verify(ctx, good)
	oidWant(t, "the same token later", err, access.CodeTokenExpired)
}

// [REQ-160] Issuer and audience: a token of another issuer or for another API is refused, and an audience that is a list is read.
func TestVerifyRefusesAnotherIssuerAndAnotherAudience(t *testing.T) {
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	v, _, _ := verifierFor(t, p, nil)
	ctx := context.Background()
	for name, mutate := range map[string]func(map[string]any){
		"issuer":            func(c map[string]any) { c["iss"] = "https://other.example.test" },
		"issuer with slash": func(c map[string]any) { c["iss"] = p.srv.URL + "/" },
		"no issuer":         func(c map[string]any) { delete(c, "iss") },
		"audience":          func(c map[string]any) { c["aud"] = "api://another.example.test" },
		"audience list":     func(c map[string]any) { c["aud"] = []string{"a", "b"} },
		"no audience":       func(c map[string]any) { delete(c, "aud") },
		"audience number":   func(c map[string]any) { c["aud"] = 7 },
		"no subject":        func(c map[string]any) { delete(c, "sub") },
		"empty subject":     func(c map[string]any) { c["sub"] = "" },
	} {
		_, err := v.Verify(ctx, p.token(k, mutate))
		oidWant(t, name, err, access.CodeTokenInvalid)
	}
	if _, err := v.Verify(ctx, p.token(k, func(c map[string]any) { c["aud"] = []string{"other", oidAudience} })); err != nil {
		t.Fatalf("an audience list that holds ours: %v", err)
	}
}

// [REQ-1289] A forged token: the signature of another key, a changed payload, a stripped signature, the algorithm none and a shared secret
// made of the public key are all refused.
func TestVerifyRefusesForgedTokens(t *testing.T) {
	k, stranger := rsaKey(t, "rsa-1", 0), rsaKey(t, "rsa-1", 1) // the stranger signs with the name of our key
	p := newFakeIdP(t, k)
	v, _, logs := verifierFor(t, p, nil)
	ctx := context.Background()
	good := p.token(k, nil)
	parts := strings.Split(good, ".")
	changed := jsonPart(t, mapWith(p.claims(), "sub", "someone-else"))
	forged := map[string]string{
		"another key":      p.token(stranger, nil),
		"changed payload":  parts[0] + "." + changed + "." + parts[2],
		"no signature":     parts[0] + "." + parts[1] + ".",
		"cut signature":    good[:len(good)-6],
		"none":             jsonPart(t, map[string]any{"alg": "none", "kid": "rsa-1"}) + "." + parts[1] + ".",
		"None":             jsonPart(t, map[string]any{"alg": "None", "kid": "rsa-1"}) + "." + parts[1] + "." + parts[2],
		"shared secret":    hs256(t, []byte(strings.Repeat("k", 32)), "rsa-1", p.claims()),
		"lower case alg":   p.sign(k, map[string]any{"alg": "rs256"}, p.claims()),
		"RS384":            p.sign(k, map[string]any{"alg": "RS384"}, p.claims()),
		"PS256":            p.sign(k, map[string]any{"alg": "PS256"}, p.claims()),
		"critical header":  p.sign(k, map[string]any{"crit": []string{"x"}, "x": 1}, p.claims()),
		"another type":     p.sign(k, map[string]any{"typ": "secevent+jwt"}, p.claims()),
		"padded signature": good + "=",
		"two parts":        parts[0] + "." + parts[1],
		"four parts":       good + ".x",
		"not a token":      "pxm_0123",
		"empty":            "",
		"header not JSON":  b64([]byte("[")) + "." + parts[1] + "." + parts[2],
	}
	for name, token := range forged {
		_, err := v.Verify(ctx, token)
		oidWant(t, name, err, access.CodeTokenInvalid)
	}
	// the wrong type of key for the algorithm: an ES256 token that names the RSA key
	e := ecKey(t, "rsa-1")
	_, err := v.Verify(ctx, p.sign(e, nil, p.claims()))
	oidWant(t, "ES256 over the name of an RSA key", err, access.CodeTokenInvalid)
	if !strings.Contains(logs.String(), "the signature does not match") || !strings.Contains(logs.String(), "the algorithm is not one that is taken") {
		t.Fatalf("the log does not say why: %s", logs.String())
	}
	for name, token := range forged {
		if len(token) > 40 && strings.Contains(logs.String(), token[len(token)-30:]) {
			t.Fatalf("the log holds the end of the token %q", name)
		}
	}
	if strings.Contains(logs.String(), parts[2]) || strings.Contains(logs.String(), parts[1]) {
		t.Fatalf("the log holds a part of a token")
	}
	if _, err = v.Verify(ctx, good); err != nil {
		t.Fatalf("the good token after the forgeries: %v", err)
	}
}

func mapWith(m map[string]any, k string, v any) map[string]any {
	m[k] = v
	return m
}

// [REQ-1289] The provider changes its keys: a token that names a new key makes one new read, an old key that went is refused after the keys are read again.
func TestVerifyFollowsAKeyRotation(t *testing.T) {
	oldK, newK := rsaKey(t, "key-old", 0), rsaKey(t, "key-new", 1)
	p := newFakeIdP(t, oldK)
	v, clock, _ := verifierFor(t, p, nil)
	ctx := context.Background()
	if _, err := v.Verify(ctx, p.token(oldK, nil)); err != nil {
		t.Fatal(err)
	}
	p.setKeys(oldK, newK) // the new key is published beside the old
	if _, err := clock.Advance(2 * time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(ctx, p.token(newK, nil)); err != nil {
		t.Fatalf("a token of the new key: %v", err)
	}
	if p.jwks.Load() != 2 {
		t.Fatalf("%d reads of the key set, want 2", p.jwks.Load())
	}
	p.setKeys(newK) // the old key is withdrawn
	if _, err := clock.Advance(2 * time.Hour); err != nil {
		t.Fatal(err)
	}
	fresh := func(c map[string]any) { c["iat"], c["exp"] = clock.Now().Unix(), clock.Now().Unix()+600 }
	_, err := v.Verify(ctx, p.token(oldK, fresh))
	oidWant(t, "a key that was withdrawn", err, access.CodeTokenInvalid)
	if _, err = v.Verify(ctx, p.token(newK, fresh)); err != nil {
		t.Fatalf("the new key: %v", err)
	}
}

// [REQ-1289] Tokens that name keys we do not have read the provider once in the time that is allowed, and again after it.
func TestVerifyReadsTheProviderAtMostOnceInTheTimeAllowed(t *testing.T) {
	k, unknown := rsaKey(t, "rsa-1", 0), rsaKey(t, "never-published", 1)
	p := newFakeIdP(t, k)
	v, clock, _ := verifierFor(t, p, nil)
	ctx := context.Background()
	if _, err := v.Verify(ctx, p.token(k, nil)); err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		_, err := v.Verify(ctx, p.sign(unknown, map[string]any{"kid": "random-" + string(rune('a'+i))}, p.claims()))
		oidWant(t, "an unknown key", err, access.CodeTokenInvalid)
	}
	if p.jwks.Load() != 1 {
		t.Fatalf("%d reads of the key set within a minute, want the first one only", p.jwks.Load())
	}
	if _, err := clock.Advance(DefaultMinRefresh + time.Second); err != nil {
		t.Fatal(err)
	}
	_, err := v.Verify(ctx, p.sign(unknown, nil, p.claims()))
	oidWant(t, "an unknown key after the time", err, access.CodeTokenInvalid)
	if p.jwks.Load() != 2 {
		t.Fatalf("%d reads after the time, want 2", p.jwks.Load())
	}
	for range 5 {
		if _, err := v.Verify(ctx, p.token(k, nil)); err != nil {
			t.Fatal(err)
		}
	}
	if p.jwks.Load() != 2 {
		t.Fatalf("known keys made a read: %d", p.jwks.Load())
	}
}

// [REQ-1289] A token with no key id is checked by the one key of its algorithm, and refused when there are several.
func TestVerifyTokenWithNoKeyId(t *testing.T) {
	k, other := rsaKey(t, "rsa-1", 0), rsaKey(t, "rsa-2", 1)
	p := newFakeIdP(t, k)
	v, _, _ := verifierFor(t, p, nil)
	ctx := context.Background()
	noKid := func(key oidKey) string { return p.sign(key, map[string]any{"kid": nil}, p.claims()) }
	if _, err := v.Verify(ctx, noKid(k)); err != nil {
		t.Fatalf("one key: %v", err)
	}
	p.setKeys(k, other)
	v2, _, _ := verifierFor(t, p, nil)
	_, err := v2.Verify(ctx, noKid(k))
	oidWant(t, "two keys of one algorithm", err, access.CodeTokenInvalid)
}

// [REQ-1289] A provider that cannot be reached is not a refusal of the token: nothing known is unavailable, and the last keys serve for a day.
func TestVerifyProviderDownIsUnavailableAndTheLastKeysServeForADay(t *testing.T) {
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	v, clock, logs := verifierFor(t, p, nil)
	ctx := context.Background()
	p.setDown(true)
	_, err := v.Verify(ctx, p.token(k, nil))
	oidWant(t, "never reached", err, CodeUnavailable)
	if _, err = clock.Advance(DefaultMinRefresh + time.Second); err != nil {
		t.Fatal(err)
	}
	p.setDown(false)
	if _, err = v.Verify(ctx, p.token(k, nil)); err != nil {
		t.Fatalf("back up: %v", err)
	}
	p.setDown(true)
	if _, err = clock.Advance(3 * time.Hour); err != nil {
		t.Fatal(err)
	}
	later := func(c map[string]any) { c["exp"] = oidEpoch + 4*3600; c["iat"] = oidEpoch + 3*3600 - 10 }
	if _, err = v.Verify(ctx, p.token(k, later)); err != nil {
		t.Fatalf("the last keys, with the provider down: %v", err)
	}
	if _, err = clock.Advance(25 * time.Hour); err != nil {
		t.Fatal(err)
	}
	later = func(c map[string]any) { c["exp"] = oidEpoch + 40*3600; c["iat"] = oidEpoch + 28*3600 }
	_, err = v.Verify(ctx, p.token(k, later))
	oidWant(t, "keys older than a day", err, CodeUnavailable)
	if !strings.Contains(logs.String(), "could not be read") {
		t.Fatalf("the failed read is not in the log: %s", logs.String())
	}
}

// [REQ-1289] A discovery document that names another issuer, or no usable key set, is not about this provider.
func TestVerifyRefusesADiscoveryDocumentThatIsNotOurs(t *testing.T) {
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	p.issuer = "https://other.example.test"
	v, _, _ := verifierFor(t, p, nil)
	_, err := v.Verify(context.Background(), p.token(k, nil))
	oidWant(t, "a document of another issuer", err, CodeUnavailable)

	q := newFakeIdP(t, oidKey{kid: "weak", rsa: weakKey(t)})
	v, _, _ = verifierFor(t, q, nil)
	_, err = v.Verify(context.Background(), q.sign(oidKey{kid: "weak", rsa: weakKey(t)}, nil, q.claims()))
	oidWant(t, "a key set with only a weak key", err, CodeUnavailable)
}

// [REQ-160] Configuration that is not an issuer, an audience or a time is refused when the verifier is made, before any token.
func TestNewRefusesConfigurationThatCannotWork(t *testing.T) {
	p := newFakeIdP(t, rsaKey(t, "rsa-1", 0))
	for name, mutate := range map[string]func(*Config){
		"no scheme":          func(c *Config) { c.Issuer = "id.example.test" },
		"ftp":                func(c *Config) { c.Issuer = "ftp://id.example.test" },
		"user information":   func(c *Config) { c.Issuer = "https://user:pw@id.example.test" },
		"a query":            func(c *Config) { c.Issuer = "https://id.example.test/?x=1" },
		"no audience":        func(c *Config) { c.Audience = "" },
		"too long a skew":    func(c *Config) { c.Skew = time.Hour },
		"a negative ttl":     func(c *Config) { c.KeyTTL = -time.Second },
		"no fetcher":         func(c *Config) { c.Fetcher = nil },
		"a negative refresh": func(c *Config) { c.MinRefresh = -1 },
	} {
		cfg := Config{Issuer: p.srv.URL, Audience: oidAudience, Fetcher: EgressFetcher{}, Clock: kernel.NewManualClock(oidNow), Log: noLog()}
		mutate(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// [REQ-160] The claims are read where the operator says: a list or one text, a path into an object, a user name of another claim.
func TestVerifyReadsTheClaimsTheOperatorNames(t *testing.T) {
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	v, _, _ := verifierFor(t, p, func(c *Config) {
		c.GroupsClaim, c.UsernameClaim, c.NameClaim = "realm_access.roles", "email", "full_name"
	})
	token := p.token(k, func(c map[string]any) {
		c["realm_access"] = map[string]any{"roles": []any{"example-ops", 7, "example-viewers"}}
		c["email"] = "kim@example.test"
		c["full_name"] = "Kim M. Example"
	})
	got, err := v.Verify(context.Background(), token)
	if err != nil || len(got.Groups) != 2 || got.Username != "kim@example.test" || got.DisplayName != "Kim M. Example" {
		t.Fatalf("claims %+v, %v", got, err)
	}
	w, _, _ := verifierFor(t, p, func(c *Config) { c.GroupsClaim = "https://example.test/groups" })
	got, err = w.Verify(context.Background(), p.token(k, func(c map[string]any) { c["https://example.test/groups"] = "just-one" }))
	if err != nil || len(got.Groups) != 1 || got.Groups[0] != "just-one" {
		t.Fatalf("one group as text: %+v, %v", got, err)
	}
	got, err = w.Verify(context.Background(), p.token(k, nil))
	if err != nil || len(got.Groups) != 0 {
		t.Fatalf("no groups: %+v, %v", got, err)
	}
}

// [REQ-1289] A token longer than the limit is not looked at.
func TestVerifyRefusesAHugeToken(t *testing.T) {
	k := rsaKey(t, "rsa-1", 0)
	p := newFakeIdP(t, k)
	v, _, _ := verifierFor(t, p, nil)
	_, err := v.Verify(context.Background(), p.token(k, func(c map[string]any) { c["pad"] = strings.Repeat("x", 40<<10) }))
	oidWant(t, "huge", err, access.CodeTokenInvalid)
	if p.disc.Load() != 0 {
		t.Fatalf("a huge token made a read of the provider")
	}
}
