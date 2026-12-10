package httpapi_test

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

const corsPage = "https://console.example.test"

func corsServer(t *testing.T, cors httpapi.CORS) (http.Handler, *strings.Builder) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &strings.Builder{}
	srv, err := httpapi.New(httpapi.Config{
		Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleViewer}},
		Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewTextHandler(logs, nil)), Version: "test", CORS: cors,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return srv.Handler(), logs
}

func corsCall(h http.Handler, method, path, origin string, header map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func preflight(h http.Handler, path, origin string) *httptest.ResponseRecorder {
	return corsCall(h, http.MethodOptions, path, origin, map[string]string{
		"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "authorization, idempotency-key, if-match, content-type",
	})
}

// [REQ-1287] CORS is off until origins are listed: no header of it is added, whatever the page asks.
func TestCORSIsOffByDefault(t *testing.T) {
	h, _ := corsServer(t, httpapi.CORS{})
	for _, rec := range []*httptest.ResponseRecorder{preflight(h, "/v1/kgs", corsPage), corsCall(h, http.MethodGet, "/v1/health/live", corsPage, nil)} {
		for name := range rec.Header() {
			if strings.HasPrefix(name, "Access-Control-") {
				t.Fatalf("%s is set with CORS off", name)
			}
		}
		if rec.Header().Get("Vary") != "" {
			t.Fatalf("Vary %q with CORS off", rec.Header().Get("Vary"))
		}
	}
}

// [REQ-1287] The preflight of an allowed origin is answered before any token is asked for, with the methods and headers the API takes and a time to keep it.
func TestCORSPreflightOfAnAllowedOrigin(t *testing.T) {
	h, _ := corsServer(t, httpapi.CORS{AllowedOrigins: []string{corsPage, "http://localhost:5173"}})
	rec := preflight(h, "/v1/proposals/p-1:approve", corsPage)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d", rec.Code)
	}
	hd := rec.Header()
	if hd.Get("Access-Control-Allow-Origin") != corsPage || hd.Get("Access-Control-Max-Age") != "600" {
		t.Fatalf("headers %v", hd)
	}
	for _, want := range []string{"Authorization", "Idempotency-Key", "If-Match", "Content-Type", "Last-Event-ID"} {
		if !strings.Contains(hd.Get("Access-Control-Allow-Headers"), want) {
			t.Errorf("%s is not allowed: %q", want, hd.Get("Access-Control-Allow-Headers"))
		}
	}
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		if !strings.Contains(hd.Get("Access-Control-Allow-Methods"), m) {
			t.Errorf("method %s is not allowed", m)
		}
	}
	if _, set := hd["Access-Control-Allow-Credentials"]; set {
		t.Fatalf("credentials are allowed")
	}
	if v := strings.Join(hd.Values("Vary"), ","); !strings.Contains(v, "Origin") || !strings.Contains(v, "Access-Control-Request-Headers") {
		t.Fatalf("Vary %q", v)
	}
	if got := preflight(h, "/v1/kgs", "http://localhost:5173"); got.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("the second origin: %v", got.Header())
	}
	if trace := rec.Header().Get("X-Trace-Id"); trace == "" {
		t.Fatalf("a preflight has no trace id")
	}
}

// [REQ-1287] The time a preflight is kept is the operator's.
func TestCORSMaxAgeIsConfigurable(t *testing.T) {
	h, _ := corsServer(t, httpapi.CORS{AllowedOrigins: []string{corsPage}, MaxAge: 2 * time.Hour})
	if got := preflight(h, "/v1/kgs", corsPage).Header().Get("Access-Control-Max-Age"); got != "7200" {
		t.Fatalf("max age %q", got)
	}
}

// [REQ-1287] An origin that is not listed gets no header on a preflight (and a 403 that says so to a person with curl), no header on the answer, and one line in the log.
func TestCORSRefusesAnOriginThatIsNotListed(t *testing.T) {
	h, logs := corsServer(t, httpapi.CORS{AllowedOrigins: []string{corsPage}})
	for _, origin := range []string{"https://evil.example.test", "http://console.example.test", "https://console.example.test:8443", "https://sub.console.example.test", "null", "https://console.example.test.evil.test"} {
		rec := preflight(h, "/v1/kgs", origin)
		if rec.Code != http.StatusForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%s: preflight %d %v", origin, rec.Code, rec.Header())
		}
		rec = corsCall(h, http.MethodGet, "/v1/health/live", origin, nil)
		if rec.Header().Get("Access-Control-Allow-Origin") != "" || rec.Header().Get("Access-Control-Expose-Headers") != "" {
			t.Errorf("%s: answer %v", origin, rec.Header())
		}
	}
	if n := strings.Count(logs.String(), "origin=https://evil.example.test"); n != 1 {
		t.Errorf("the refused origin is in the log %d times: %s", n, logs.String())
	}
	two := httptest.NewRequest(http.MethodGet, "/v1/health/live", nil)
	two.Header.Add("Origin", corsPage)
	two.Header.Add("Origin", "https://evil.example.test")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, two)
	if rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("two Origin headers were taken")
	}
}

// [REQ-1287] The answers to an allowed origin, the refusals of a missing token and the limits too, carry the origin and the headers a page reads.
func TestCORSHeadersAreOnEveryAnswerToAnAllowedOrigin(t *testing.T) {
	h, _ := corsServer(t, httpapi.CORS{AllowedOrigins: []string{corsPage}})
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"open route":   corsCall(h, http.MethodGet, "/v1/health/live", corsPage, nil),
		"no token":     corsCall(h, http.MethodGet, "/v1/kgs", corsPage, nil),
		"bad token":    corsCall(h, http.MethodGet, "/v1/kgs", corsPage, map[string]string{"Authorization": "Bearer nope"}),
		"unknown path": corsCall(h, http.MethodGet, "/v1/no-such", corsPage, nil),
	} {
		hd := rec.Header()
		if hd.Get("Access-Control-Allow-Origin") != corsPage {
			t.Errorf("%s: allow-origin %q", name, hd.Get("Access-Control-Allow-Origin"))
		}
		for _, want := range []string{"ETag", "Retry-After", "Location", "RateLimit", "X-Trace-Id", "Idempotent-Replayed"} {
			if !strings.Contains(hd.Get("Access-Control-Expose-Headers"), want) {
				t.Errorf("%s: %s is not exposed", name, want)
			}
		}
		if !strings.Contains(strings.Join(hd.Values("Vary"), ","), "Origin") {
			t.Errorf("%s: no Vary: Origin", name)
		}
		if _, set := hd["Access-Control-Allow-Credentials"]; set {
			t.Errorf("%s: credentials", name)
		}
	}
	if got := corsCall(h, http.MethodGet, "/v1/health/live", "", nil); got.Header().Get("Access-Control-Allow-Origin") != "" || got.Header().Get("Vary") != "Origin" {
		t.Errorf("a call with no origin: %v", got.Header())
	}
	if got := corsCall(h, http.MethodGet, "/", corsPage, nil); got.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("a path outside the API got a header")
	}
	if got := corsCall(h, http.MethodOptions, "/v1/kgs", corsPage, nil); got.Header().Get("Access-Control-Allow-Origin") != corsPage {
		t.Errorf("an OPTIONS that is no preflight is an ordinary call: %v", got.Header())
	}
}

// [REQ-1287] What cannot be an origin is refused when the flag is read and when the server is made.
func TestCORSOriginsAreOriginsOnly(t *testing.T) {
	for _, bad := range []string{"*", "null", "https://*.example.test", "console.example.test", "https://console.example.test/", "https://console.example.test/app",
		"https://console.example.test?x=1", "ftp://console.example.test", "https://user@console.example.test", "https://console.example.test:99999", "https://", "https://console.example.test:abc"} {
		if _, err := httpapi.ParseCORSOrigins(bad); err == nil {
			t.Errorf("%q was accepted by the flag", bad)
		}
		reg, _ := model.LoadStandard()
		_, err := httpapi.New(httpapi.Config{Registry: reg, Clock: kernel.NewManualClock(time.Unix(0, 0)), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler), CORS: httpapi.CORS{AllowedOrigins: []string{bad}}})
		if err == nil {
			t.Errorf("%q was accepted by the server", bad)
		}
	}
	got, err := httpapi.ParseCORSOrigins(" HTTPS://Console.Example.Test , http://localhost:5173,,")
	if err != nil || len(got) != 2 || got[0] != corsPage || got[1] != "http://localhost:5173" {
		t.Fatalf("%v, %v", got, err)
	}
	if got, err := httpapi.ParseCORSOrigins(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v, %v", got, err)
	}
	reg, _ := model.LoadStandard()
	if _, err := httpapi.New(httpapi.Config{Registry: reg, Clock: kernel.NewManualClock(time.Unix(0, 0)), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.DiscardHandler),
		CORS: httpapi.CORS{AllowedOrigins: []string{corsPage}, MaxAge: 48 * time.Hour}}); err == nil {
		t.Errorf("a preflight kept for two days was accepted")
	}
}

// [REQ-1288] A token in the address is not read, on the stream of events or anywhere: the stream is read with fetch and its header.
func TestATokenInTheAddressIsNotAToken(t *testing.T) {
	h, _ := corsServer(t, httpapi.CORS{AllowedOrigins: []string{corsPage}})
	for _, path := range []string{"/v1/events/stream?access_token=" + testToken, "/v1/events?token=" + testToken, "/v1/kgs?access_token=" + testToken, "/v1/kgs?authorization=Bearer%20" + testToken} {
		accept := "application/json"
		if strings.Contains(path, "/stream") {
			accept = "text/event-stream"
		}
		rec := corsCall(h, http.MethodGet, path, corsPage, map[string]string{"Accept": accept})
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", path, rec.Code)
		}
	}
}
