package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// oidcIdP is a provider of the tests: one P-256 key, its discovery document and its key set, and the tokens it signs.
type oidcIdP struct {
	srv  *httptest.Server
	key  *ecdsa.PrivateKey
	down atomic.Bool
}

func newOIDCIdP(t *testing.T) *oidcIdP {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p := &oidcIdP{key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.srv.URL, "jwks_uri": p.srv.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "EC", "crv": "P-256", "kid": "k1", "use": "sig", "x": b64(key.X.FillBytes(make([]byte, 32))), "y": b64(key.Y.FillBytes(make([]byte, 32))),
		}}})
	})
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if p.down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *oidcIdP) token(t *testing.T, now int64, audience string, groups ...string) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	part := func(v any) string {
		raw, _ := json.Marshal(v)
		return b64(raw)
	}
	signed := part(map[string]string{"alg": "ES256", "kid": "k1", "typ": "at+jwt"}) + "." + part(map[string]any{
		"iss": p.srv.URL, "aud": audience, "sub": "subject-0001", "iat": now - 5, "exp": now + 300,
		"preferred_username": "Kim", "name": "Kim Example", "groups": groups,
	})
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signed + "." + b64(append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...))
}

const oidcRules = `{"rules": [
	{"group": "example-viewers", "role": "viewer", "kgs": ["prod"], "max_grade": "restricted"},
	{"group": "example-admins", "role": "admin"}
]}`

func oidcGet(t *testing.T, client *http.Client, url, token string, header map[string]string) (int, http.Header, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

// [REQ-160] [REQ-1286] [REQ-1287] A production server that is given a provider takes its tokens beside its own: the groups become roles, a person is one subject from
// one call to the next, a token for another audience is refused, a person who left every group can do nothing, and the page of an allowed
// origin is let in by the preflight.
func TestAProductionServerTakesTheTokensOfAnOIDCProvider(t *testing.T) {
	dir, root := athBootstrap(t)
	idp := newOIDCIdP(t)
	srv := athServe(t, dir, map[string]string{"/rules.json": oidcRules}, nil,
		"-oidc-issuer", idp.srv.URL, "-oidc-audience", "api://praxium.example.test", "-oidc-rules-file", "/rules.json",
		"-api-allowed-origins", "https://console.example.test")
	now := srv.d.clock.Now().Unix()
	client := &http.Client{}
	aud := "api://praxium.example.test"

	viewer := idp.token(t, now, aud, "example-viewers")
	code, header, body := oidcGet(t, client, srv.endpoint+"/v1/tokens/current", viewer, map[string]string{"Origin": "https://console.example.test"})
	if code != 200 || !strings.Contains(body, `"kind":"person"`) || !strings.Contains(body, `"viewer"`) || !strings.Contains(body, `"kim-`) {
		t.Fatalf("whoami as the viewer: %d %s", code, body)
	}
	if header.Get("Access-Control-Allow-Origin") != "https://console.example.test" {
		t.Fatalf("no CORS headers on the answer: %v", header)
	}
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/kgs", viewer, nil); code != 200 {
		t.Fatalf("the viewer reads the KGs: %d %s", code, body)
	}
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/users", viewer, nil); code != 403 || !strings.Contains(body, "permission.role_missing") {
		t.Fatalf("the viewer must not manage: %d %s", code, body)
	}
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/users", idp.token(t, now, aud, "example-admins"), nil); code != 200 || !strings.Contains(body, "kim-") {
		t.Fatalf("the administrator group manages: %d %s", code, body)
	}
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/kgs", idp.token(t, now, "api://another.example.test", "example-viewers"), nil); code != 401 || !strings.Contains(body, "auth.token_invalid") {
		t.Fatalf("a token for another audience: %d %s", code, body)
	}
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/kgs", idp.token(t, now-4000, aud, "example-viewers"), nil); code != 401 || !strings.Contains(body, "auth.token_expired") {
		t.Fatalf("an expired token: %d %s", code, body)
	}
	if code, _, _ := oidcGet(t, client, srv.endpoint+"/v1/kgs?access_token="+viewer, "", nil); code != 401 {
		t.Fatalf("a token in the address: %d", code)
	}
	nobody := idp.token(t, now, aud, "somebody-elses")
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/tokens/current", nobody, nil); code != 200 || strings.Contains(body, `"viewer"`) {
		t.Fatalf("a person in no group is signed in with no role: %d %s", code, body)
	}
	if code, _, body := oidcGet(t, client, srv.endpoint+"/v1/kgs", nobody, nil); code != 403 {
		t.Fatalf("a person in no group reads: %d %s", code, body)
	}
	// the built-in tokens and the management of the people go on as before; the person is a user the administrator sees
	if code, out, _ := srv.as(root, "admin", "user", "list"); code != 0 || !strings.Contains(out, "kim-") {
		t.Fatalf("the person is not among the users: %d %q", code, out)
	}
	// the provider goes down: the keys it gave serve, and a token is not called bad
	idp.down.Store(true)
	if code, _, _ := oidcGet(t, client, srv.endpoint+"/v1/kgs", viewer, nil); code != 200 {
		t.Fatalf("with the provider down: %d", code)
	}
	// the preflight is answered with no token, for the origin that is listed and for no other
	pre := func(origin string) int {
		req, _ := http.NewRequest(http.MethodOptions, srv.endpoint+"/v1/kgs", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "authorization")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if pre("https://console.example.test") != 204 || pre("https://evil.example.test") != 403 {
		t.Fatalf("the preflight does not follow the list of origins")
	}
	if text := srv.stderr(); strings.Contains(text, viewer) || strings.Contains(text, strings.Split(viewer, ".")[2]) {
		t.Fatalf("a token is in the log")
	}
}

// [REQ-160] [REQ-1286] [REQ-1287] What cannot work is refused before the store is opened or the address is taken.
func TestTheFlagsOfTheSignInAreCheckedAtTheStart(t *testing.T) {
	dir, _ := athBootstrap(t)
	idp := newOIDCIdP(t)
	base := []string{"-store", "file", "-store-data-dir", dir}
	full := []string{"-oidc-issuer", idp.srv.URL, "-oidc-audience", "api://x", "-oidc-rules-file", "/rules.json"}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no audience", []string{"-oidc-issuer", idp.srv.URL, "-oidc-rules-file", "/rules.json"}, "-oidc-audience"},
		{"no rules", []string{"-oidc-issuer", idp.srv.URL, "-oidc-audience", "api://x"}, "-oidc-rules-file"},
		{"rules that are not there", []string{"-oidc-issuer", idp.srv.URL, "-oidc-audience", "api://x", "-oidc-rules-file", "/nowhere.json"}, "cannot read the rules"},
		{"rules that give too much", append(append([]string{}, full[:4]...), "-oidc-rules-file", "/bad.json"), "role"},
		{"an issuer that is not an address", []string{"-oidc-issuer", "id.example.test", "-oidc-audience", "api://x", "-oidc-rules-file", "/rules.json"}, "-oidc-issuer"},
		{"a flag of the sign-in without the issuer", []string{"-oidc-audience", "api://x"}, "belongs to -oidc-issuer"},
		{"a skew that is too long", append(append([]string{}, full...), "-oidc-clock-skew", "1h"), "skew"},
		{"an authority that is not there", append(append([]string{}, full...), "-oidc-ca-file", "/nowhere.pem"), "-oidc-ca-file"},
		{"a wildcard origin", []string{"-api-allowed-origins", "*"}, "-api-allowed-origins"},
		{"an origin with a path", []string{"-api-allowed-origins", "https://console.example.test/app"}, "-api-allowed-origins"},
		{"a time without origins", []string{"-api-cors-max-age", "5m"}, "-api-cors-max-age"},
		{"a time that is too long", []string{"-api-allowed-origins", "https://console.example.test", "-api-cors-max-age", "48h"}, "-api-cors-max-age"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, listeners, stop := apiDeps(map[string]string{"/rules.json": oidcRules, "/bad.json": `{"rules": [{"group": "g", "role": "ingester"}]}`}, nil)
			defer stop()
			code, _, errOut := athRun(t, d, append(append([]string{"api", "serve", "-mode", "production"}, base...), tt.args...)...)
			if code != exitFailure || !strings.Contains(errOut, tt.want) {
				t.Fatalf("code %d, stderr %q, want it to mention %q", code, errOut, tt.want)
			}
			select {
			case <-listeners:
				t.Fatal("the server listened")
			default:
			}
		})
	}
	d, _, stop := apiDeps(map[string]string{"/rules.json": oidcRules}, map[string]string{"PRAXIUM_DEV_TOKEN": ""})
	defer stop()
	code, _, errOut := athRun(t, d, append([]string{"api", "serve", "-mode", "development", "-dev-token-file", "/rules.json"}, full...)...)
	if code != exitFailure || !strings.Contains(errOut, "-oidc-issuer belongs to -mode production") {
		t.Fatalf("development with a provider: %d %q", code, errOut)
	}
}
