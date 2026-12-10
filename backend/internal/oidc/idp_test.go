package oidc

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The fake identity provider of the tests: a server that makes its own keys with the standard library and publishes the discovery document and
// the key set, and signs the tokens a test asks for. It is the only file of this package that imports net/http.

const (
	oidAudience = "api://praxium.example.test"
	oidEpoch    = int64(1_900_000_000)
)

var oidNow = time.Unix(oidEpoch, 0).UTC()

type oidKey struct {
	kid string
	rsa *rsa.PrivateKey
	ec  *ecdsa.PrivateKey
}

var (
	oidRSAOnce sync.Once
	oidRSAKeys []*rsa.PrivateKey
)

// oidRSA gives distinct RSA keys that are made once for the whole run (making one takes a moment).
func oidRSA(t *testing.T, n int) *rsa.PrivateKey {
	t.Helper()
	oidRSAOnce.Do(func() {
		for range 4 {
			k, err := rsa.GenerateKey(testStream, 2048)
			if err != nil {
				panic(err)
			}
			oidRSAKeys = append(oidRSAKeys, k)
		}
	})
	return oidRSAKeys[n]
}

type fakeIdP struct {
	t      *testing.T
	srv    *httptest.Server
	mu     sync.Mutex
	keys   []oidKey
	issuer string // what the discovery document says
	down   bool
	disc   atomic.Int32
	jwks   atomic.Int32
}

func newFakeIdP(t *testing.T, keys ...oidKey) *fakeIdP {
	t.Helper()
	p := &fakeIdP{t: t, keys: keys}
	p.srv = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.srv.Close)
	p.issuer = p.srv.URL
	return p
}

func (p *fakeIdP) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.down {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		p.disc.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.issuer, "jwks_uri": p.srv.URL + "/keys?v=1"})
	case "/keys":
		p.jwks.Add(1)
		var keys []map[string]string
		for _, k := range p.keys {
			keys = append(keys, publicJWK(k))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
	default:
		http.NotFound(w, r)
	}
}

func publicJWK(k oidKey) map[string]string {
	if k.rsa != nil {
		return map[string]string{"kty": "RSA", "kid": k.kid, "use": "sig", "alg": "RS256", "n": b64(k.rsa.N.Bytes()), "e": b64(big.NewInt(int64(k.rsa.E)).Bytes())}
	}
	x, y := k.ec.X.FillBytes(make([]byte, 32)), k.ec.Y.FillBytes(make([]byte, 32))
	return map[string]string{"kty": "EC", "kid": k.kid, "use": "sig", "crv": "P-256", "x": b64(x), "y": b64(y)}
}

func (p *fakeIdP) setKeys(keys ...oidKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.keys = keys
}

func (p *fakeIdP) setDown(down bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = down
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// claims is the payload of a good token; a test changes what it wants to break.
func (p *fakeIdP) claims() map[string]any {
	return map[string]any{
		"iss": p.srv.URL, "aud": oidAudience, "sub": "7c1f0e52-example-subject", "exp": oidEpoch + 600, "iat": oidEpoch - 10,
		"preferred_username": "kim", "name": "Kim Example", "groups": []string{"example-viewers", "example-ops"},
	}
}

func jsonPart(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b64(raw)
}

// sign makes a signed token with the header and the claims it is given, by the key (RS256 or ES256 by its type).
func (p *fakeIdP) sign(k oidKey, header map[string]any, claims map[string]any) string {
	p.t.Helper()
	if header == nil {
		header = map[string]any{}
	}
	if _, ok := header["alg"]; !ok {
		header["alg"] = map[bool]string{true: AlgRS256, false: AlgES256}[k.rsa != nil]
	}
	if _, ok := header["kid"]; !ok {
		header["kid"] = k.kid
	}
	signed := jsonPart(p.t, header) + "." + jsonPart(p.t, claims)
	sum := sha256.Sum256([]byte(signed))
	var sig []byte
	var err error
	if k.rsa != nil {
		sig, err = rsa.SignPKCS1v15(testStream, k.rsa, crypto.SHA256, sum[:])
	} else {
		var r, s *big.Int
		if r, s, err = ecdsa.Sign(testStream, k.ec, sum[:]); err == nil {
			sig = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
		}
	}
	if err != nil {
		p.t.Fatal(err)
	}
	return signed + "." + b64(sig)
}

func (p *fakeIdP) token(k oidKey, mutate func(map[string]any)) string {
	c := p.claims()
	if mutate != nil {
		mutate(c)
	}
	return p.sign(k, nil, c)
}

// hs256 is a token signed with a shared secret, the kind a confused verifier would take with the public key as the secret.
func hs256(t *testing.T, secret []byte, kid string, claims map[string]any) string {
	signed := jsonPart(t, map[string]any{"alg": "HS256", "kid": kid}) + "." + jsonPart(t, claims)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signed))
	return signed + "." + b64(mac.Sum(nil))
}

func rsaKey(t *testing.T, kid string, n int) oidKey { return oidKey{kid: kid, rsa: oidRSA(t, n)} }

func ecKey(t *testing.T, kid string) oidKey {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), testStream)
	if err != nil {
		t.Fatal(err)
	}
	return oidKey{kid: kid, ec: k}
}

// logBuffer is a log kept in memory, for the tests that look at what the log holds.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// verifierFor makes a verifier of the fake provider over the egress client, with a clock a test moves.
func verifierFor(t *testing.T, p *fakeIdP, mutate func(*Config)) (*Verifier, *kernel.ManualClock, *logBuffer) {
	t.Helper()
	dialer, err := egress.New(egress.Config{})
	if err != nil {
		t.Fatal(err)
	}
	client, err := egress.NewClient(dialer, egress.ClientOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.CloseIdleConnections)
	clock := kernel.NewManualClock(oidNow)
	logs := &logBuffer{}
	cfg := Config{Issuer: p.srv.URL, Audience: oidAudience, Fetcher: EgressFetcher{Client: client}, Clock: clock, Log: slog.New(slog.NewJSONHandler(logs, nil))}
	if mutate != nil {
		mutate(&cfg)
	}
	v, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return v, clock, logs
}

var (
	oidWeakOnce sync.Once
	oidWeak     *rsa.PrivateKey
)

// weakKey is an RSA key below the size this package takes.
func weakKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	oidWeakOnce.Do(func() {
		k, err := rsa.GenerateKey(testStream, 1024)
		if err != nil {
			panic(err)
		}
		oidWeak = k
	})
	return oidWeak
}

func noLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// testStream is a fixed byte stream: the keys of a test live for one run and protect nothing, and a test that reads no
// system entropy is the same on every run (REQ-001).
var testStream = &fixedStream{}

type fixedStream struct {
	mu sync.Mutex
	n  uint64
}

func (s *fixedStream) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := 0; i < len(p); {
		s.n++
		sum := sha256.Sum256([]byte("praxium oidc test stream " + strconv.FormatUint(s.n, 10)))
		i += copy(p[i:], sum[:])
	}
	return len(p), nil
}
