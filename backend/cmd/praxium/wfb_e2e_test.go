package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The first end-to-end tests of ADR-0256: a real server on PostgreSQL with the users and tokens of the product, and nothing but REST after the first
// administrator (which `praxium admin bootstrap` makes: a server with no administrator has no one to call it). Every helper starts with wfb. The names are
// made up (example.test); no value is real.

// wfbReply is an answer of the server.
type wfbReply struct {
	status int
	header http.Header
	doc    map[string]any
	text   string
}

var wfbKeys atomic.Int64

// wfbCall calls the server as the holder of the token with a new Idempotency-Key on every change; headers are pairs. A 429 is waited out and sent again.
func wfbCall(t *testing.T, endpoint, method, path, token, body string, headers ...string) wfbReply {
	t.Helper()
	for attempt := 0; ; attempt++ {
		var rd io.Reader
		if body != "" {
			rd = bytes.NewReader([]byte(body))
		}
		req, err := http.NewRequest(method, endpoint+path, rd)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if method == http.MethodPost {
			req.Header.Set("Idempotency-Key", fmt.Sprintf("wfb-e2e-%06d", wfbKeys.Add(1)))
		}
		for i := 0; i+1 < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && attempt < 10 {
			time.Sleep(time.Second)
			continue
		}
		out := wfbReply{status: resp.StatusCode, header: resp.Header, text: string(raw)}
		_ = json.Unmarshal(raw, &out.doc)
		wfbHeld(t, method, path, out)
		return out
	}
}

// at reads a value of the answer by a path of keys.
func (r wfbReply) at(keys ...string) any {
	var cur any = r.doc
	for _, k := range keys {
		m, _ := cur.(map[string]any)
		cur = m[k]
	}
	return cur
}

// wfbWant fails the test when the answer is not the status given.
func wfbWant(t *testing.T, what string, r wfbReply, status int) {
	t.Helper()
	if r.status != status {
		t.Fatalf("%s: %d, want %d: %s", what, r.status, status, r.text)
	}
}

// wfbRefusedForRoles holds the answer to be the 403 that tells the roles held, the roles asked and the roles missing.
func wfbRefusedForRoles(t *testing.T, what string, r wfbReply) {
	t.Helper()
	wfbWant(t, what, r, http.StatusForbidden)
	for _, k := range []string{"held_roles", "required", "missing"} {
		if r.at("params", k) == nil {
			t.Errorf("%s: params.%s is not in the refusal: %s", what, k, r.text)
		}
	}
}

// wfbBootstrapPG makes the first administrator in the PostgreSQL store of dsnPath and returns its token.
func wfbBootstrapPG(t *testing.T, dsnPath string) string {
	t.Helper()
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	d.env.ReadFile = os.ReadFile
	code, out, errOut := athRun(t, d, "admin", "bootstrap", "-name", "root", "-store", "postgres", "-store-dsn-file", dsnPath)
	token := strings.TrimSpace(out)
	if code != exitOK || !athToken.MatchString(token) {
		t.Fatalf("bootstrap: %d %q %q", code, out, errOut)
	}
	return token
}

// wfbUser makes a user over REST and a token of it, and returns the token.
func wfbUser(t *testing.T, endpoint, admin, name string, roles ...string) string {
	t.Helper()
	list, _ := json.Marshal(roles)
	wfbWant(t, "make "+name, wfbCall(t, endpoint, "POST", "/v1/users", admin, fmt.Sprintf(`{"name":%q,"display_name":%q,"roles":%s}`, name, name, list)), http.StatusCreated)
	issued := wfbCall(t, endpoint, "POST", "/v1/tokens", admin, fmt.Sprintf(`{"owner":%q,"expires_in_days":30}`, name))
	wfbWant(t, "token of "+name, issued, http.StatusCreated)
	return issued.at("data", "token").(string)
}

// [REQ-1910] [REQ-1911] [REQ-1912] [REQ-1913] [REQ-1915] [REQ-1927] [REQ-1929]
// From a new installation, over REST only: a user is read and its roles changed by the tag read, a disabled user is turned on again and the tokens it held
// do not come back, a token of a service account is rotated with the old one good for the grace and the new secret shown once and never logged, and the
// numbers of compatibility are in the server numbers. Each step is also tried by a caller who may not do it.
func TestWfbAccessOverRestFromANewInstallation(t *testing.T) {
	dsn := pgstore.NewTestDatabase(t)
	path := dsnFile(t, dsn)
	root := wfbBootstrapPG(t, path)
	s := athServeWith(t, []string{"-store", "postgres", "-store-dsn-file", path}, nil, nil)
	ep := s.endpoint

	ada := wfbUser(t, ep, root, "ada", "viewer")
	adaRead := wfbCall(t, ep, "GET", "/v1/users/ada", ada, "")
	wfbRefusedForRoles(t, "a viewer reads a user", adaRead)

	read := wfbCall(t, ep, "GET", "/v1/users/ada", root, "")
	wfbWant(t, "read", read, 200)
	tag := read.header.Get("ETag")
	if tag == "" || read.at("data", "etag") != tag || read.at("data", "external") != false {
		t.Fatalf("the tag and the external mark: %s", read.text)
	}
	body := `{"roles":["viewer","editor"],"reason":"joins the editing team"}`
	wfbWant(t, "no If-Match", wfbCall(t, ep, "PATCH", "/v1/users/ada", root, body), http.StatusPreconditionRequired)
	wfbWant(t, "a stale tag", wfbCall(t, ep, "PATCH", "/v1/users/ada", root, body, "If-Match", `"0000"`), http.StatusPreconditionFailed)
	wfbRefusedForRoles(t, "a viewer changes roles", wfbCall(t, ep, "PATCH", "/v1/users/ada", ada, body, "If-Match", tag))
	wfbWant(t, "no reason", wfbCall(t, ep, "PATCH", "/v1/users/ada", root, `{"roles":["viewer"]}`, "If-Match", tag), 422)
	changed := wfbCall(t, ep, "PATCH", "/v1/users/ada", root, body, "If-Match", tag)
	wfbWant(t, "change", changed, 200)
	if changed.header.Get("ETag") == tag || len(changed.at("data", "roles").([]any)) != 2 {
		t.Fatalf("the change moves the tag and puts the roles: %s", changed.text)
	}
	rootRead := wfbCall(t, ep, "GET", "/v1/users/root", root, "")
	wfbWant(t, "an administrator changes its own roles", wfbCall(t, ep, "PATCH", "/v1/users/root", root, `{"roles":["viewer"],"reason":"x"}`, "If-Match", rootRead.header.Get("ETag")), http.StatusConflict)
	if again := wfbCall(t, ep, "PATCH", "/v1/users/ada", root, body, "If-Match", tag); again.status != http.StatusPreconditionFailed {
		t.Fatalf("the tag read before the change is stale after it: %d", again.status)
	}

	// disabling refuses the tokens, turning on again ends them for good and a new token works
	wfbWant(t, "disable", wfbCall(t, ep, "POST", "/v1/users/ada:disable", root, ""), 200)
	wfbWant(t, "a token of a disabled user", wfbCall(t, ep, "GET", "/v1/tokens/current", ada, ""), http.StatusUnauthorized)
	vera := wfbUser(t, ep, root, "vera", "viewer")
	wfbRefusedForRoles(t, "a viewer turns a user on", wfbCall(t, ep, "POST", "/v1/users/ada:enable", vera, ""))
	on := wfbCall(t, ep, "POST", "/v1/users/ada:enable", root, "")
	wfbWant(t, "enable", on, 200)
	if on.at("data", "state") != "active" || on.at("meta", "tokens_ended") != float64(1) {
		t.Fatalf("enable says the user is active and one token ended: %s", on.text)
	}
	wfbWant(t, "an old token does not come back", wfbCall(t, ep, "GET", "/v1/tokens/current", ada, ""), http.StatusUnauthorized)
	fresh := wfbCall(t, ep, "POST", "/v1/tokens", root, `{"owner":"ada","expires_in_days":30}`)
	wfbWant(t, "a new token", fresh, http.StatusCreated)
	wfbWant(t, "the new token works", wfbCall(t, ep, "GET", "/v1/tokens/current", fresh.at("data", "token").(string), ""), 200)
	wfbWant(t, "a user that does not exist", wfbCall(t, ep, "POST", "/v1/users/nobody:enable", root, ""), http.StatusNotFound)

	// the rotation of a token of a service account
	wfbWant(t, "make the account", wfbCall(t, ep, "POST", "/v1/system-accounts", root, `{"name":"feed","roles":["ingester"]}`), http.StatusCreated)
	first := wfbCall(t, ep, "POST", "/v1/tokens", root, `{"owner":"feed","roles":["ingester"],"expires_in_days":30}`)
	wfbWant(t, "first token", first, http.StatusCreated)
	oldSecret, oldID := first.at("data", "token").(string), first.at("data", "id").(string)
	target := "/v1/system-accounts/feed:rotate-token"
	wfbRefusedForRoles(t, "a viewer rotates", wfbCall(t, ep, "POST", target, vera, fmt.Sprintf(`{"token_id":%q}`, oldID)))
	wfbWant(t, "no token id", wfbCall(t, ep, "POST", target, root, `{}`), 422)
	wfbWant(t, "a grace too long", wfbCall(t, ep, "POST", target, root, fmt.Sprintf(`{"token_id":%q,"grace_seconds":999999}`, oldID)), 422)
	wfbWant(t, "an account that is a user", wfbCall(t, ep, "POST", "/v1/system-accounts/ada:rotate-token", root, fmt.Sprintf(`{"token_id":%q}`, oldID)), http.StatusNotFound)
	// what is not found is named: the token (a token of another account is not found for this one), or the account
	unknown := wfbCall(t, ep, "POST", target, root, `{"token_id":"tok_unknown"}`)
	wfbWant(t, "a token that does not exist", unknown, http.StatusNotFound)
	if unknown.at("params", "id") != "tok_unknown" || unknown.at("params", "resource") != "token" || !strings.Contains(fmt.Sprint(unknown.at("detail")), "tok_unknown") || strings.Contains(fmt.Sprint(unknown.at("detail")), "rotate-token") {
		t.Fatalf("the refusal names the token, not the route: %s", unknown.text)
	}
	wfbWant(t, "a second account", wfbCall(t, ep, "POST", "/v1/system-accounts", root, `{"name":"other","roles":["ingester"]}`), http.StatusCreated)
	foreign := wfbCall(t, ep, "POST", "/v1/tokens", root, `{"owner":"other","roles":["ingester"],"expires_in_days":30}`)
	wfbWant(t, "a token of the second account", foreign, http.StatusCreated)
	foreignID := foreign.at("data", "id").(string)
	other := wfbCall(t, ep, "POST", target, root, fmt.Sprintf(`{"token_id":%q}`, foreignID))
	wfbWant(t, "a token of another account is not found for this one", other, http.StatusNotFound)
	if other.at("params", "id") != foreignID || other.at("params", "resource") != "token" {
		t.Fatalf("the refusal names the token: %s", other.text)
	}
	wfbWant(t, "a user's token", wfbCall(t, ep, "POST", target, root, fmt.Sprintf(`{"token_id":%q}`, fresh.at("data", "id").(string))), http.StatusNotFound)
	missing := wfbCall(t, ep, "POST", "/v1/system-accounts/nobody:rotate-token", root, fmt.Sprintf(`{"token_id":%q}`, oldID))
	wfbWant(t, "an account that does not exist", missing, http.StatusNotFound)
	if missing.at("params", "id") != "nobody" || missing.at("params", "resource") != "system_account" {
		t.Fatalf("the refusal names the account: %s", missing.text)
	}
	wfbWant(t, "the token of the other account was not touched", wfbCall(t, ep, "GET", "/v1/tokens/"+foreignID, root, ""), 200)
	rotated := wfbCall(t, ep, "POST", target, root, fmt.Sprintf(`{"token_id":%q,"grace_seconds":3600}`, oldID))
	wfbWant(t, "rotate", rotated, http.StatusCreated)
	newSecret, newID := rotated.at("data", "token").(string), rotated.at("data", "id").(string)
	if !athToken.MatchString(newSecret) || newID == oldID || rotated.at("meta", "replaced", "replaced_by") != newID || rotated.at("meta", "grace_seconds") != float64(3600) {
		t.Fatalf("the new token with its secret and the old one named: %s", rotated.text)
	}
	wfbWant(t, "the old token in its grace", wfbCall(t, ep, "GET", "/v1/tokens/current", oldSecret, ""), 200)
	wfbWant(t, "the new token", wfbCall(t, ep, "GET", "/v1/tokens/current", newSecret, ""), 200)
	listed := wfbCall(t, ep, "GET", "/v1/tokens/"+oldID, root, "")
	if strings.Contains(listed.text, newSecret) || strings.Contains(listed.text, oldSecret) || listed.at("data", "token", "replaced_by") != newID {
		t.Fatalf("a read of a token names its successor and holds no secret: %s", listed.text)
	}
	wfbWant(t, "a token that was rotated is not rotated twice", wfbCall(t, ep, "POST", target, root, fmt.Sprintf(`{"token_id":%q}`, oldID)), http.StatusConflict)
	now := wfbCall(t, ep, "POST", target, root, fmt.Sprintf(`{"token_id":%q,"grace_seconds":0}`, newID))
	wfbWant(t, "rotate with no grace", now, http.StatusCreated)
	wfbWant(t, "a grace of 0 stops the old token at once", wfbCall(t, ep, "GET", "/v1/tokens/current", newSecret, ""), http.StatusUnauthorized)
	for _, secret := range []string{oldSecret, newSecret, now.at("data", "token").(string)} {
		if strings.Contains(s.stderr(), secret[strings.LastIndex(secret, "_")+1:]) {
			t.Fatalf("the secret of a token is in the log of the server")
		}
	}

	// the numbers of compatibility are a section of the server numbers, for operators and administrators
	info := wfbCall(t, ep, "GET", "/v1/server-info", root, "")
	wfbWant(t, "server info", info, 200)
	releases, _ := info.at("data", "compat", "releases").([]any)
	if len(releases) == 0 || info.at("data", "compat", "standard_model_hash") == "" || info.at("data", "compat", "formats") == nil {
		t.Fatalf("the section compat: %s", info.text)
	}
	code, out, _ := athRun(t, s.d, "version", "--compat", "--json")
	var rep compatReport
	if code != exitOK || json.Unmarshal([]byte(out), &rep) != nil || len(rep.Releases) != len(releases) || info.at("data", "compat", "standard_model_hash") != rep.Standard {
		t.Fatalf("the command and the route say the same: %d %v", code, len(releases))
	}
	wfbRefusedForRoles(t, "a viewer reads the numbers", wfbCall(t, ep, "GET", "/v1/server-info", vera, ""))
}
