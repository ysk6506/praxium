package httpapi_test

import (
	"net/http"
	"strings"
	"testing"
)

// The routes of one user and of the rotation of a token (ADR-0256). What they decide (the rules of the roles and the grace) is tested in the identity unit
// and, end to end, in cmd/praxium; here the status, the tags, the shape and the refusals of the routes are.

func wfbParams(t *testing.T, r reply) map[string]any {
	t.Helper()
	p, _ := r.json(t)["params"].(map[string]any)
	if p == nil {
		t.Fatalf("no params in %s", r.body)
	}
	return p
}

// [REQ-1910]
func TestAUserIsReadWithItsTagAndAReaderIsRefusedWithTheRolesItLacks(t *testing.T) {
	r := idhNewRig(t, false)
	got := r.idhSend("GET", "/v1/users/ada", idhAdminToken, "")
	if got.status != http.StatusOK || got.header.Get("ETag") == "" {
		t.Fatalf("read: %d %s", got.status, got.body)
	}
	idhFits(t, "GET", "/v1/users/{user_id}", got)
	data := idhData(t, got)
	if data["etag"] != got.header.Get("ETag") || data["external"] != false {
		t.Fatalf("the tag in the field and in the header must be the same one: %s", got.body)
	}
	if missing := r.idhSend("GET", "/v1/users/nobody", idhAdminToken, ""); missing.status != http.StatusNotFound {
		t.Fatalf("a user that does not exist: %d %s", missing.status, missing.body)
	}
	denied := r.idhSend("GET", "/v1/users/ada", idhReaderToken, "")
	if denied.status != http.StatusForbidden {
		t.Fatalf("a viewer reads a user: %d %s", denied.status, denied.body)
	}
	p := wfbParams(t, denied)
	for _, k := range []string{"held_roles", "required", "missing"} {
		if p[k] == nil {
			t.Errorf("the refusal lacks params.%s: %s", k, denied.body)
		}
	}
	if anon := r.idhSend("GET", "/v1/users/ada", "", ""); anon.status != http.StatusUnauthorized {
		t.Fatalf("no token: %d", anon.status)
	}
}

// [REQ-1911]
func TestRolesAreChangedUnderTheTagOfTheReadAndOnlyByAnAdministrator(t *testing.T) {
	r := idhNewRig(t, false)
	read := r.idhSend("GET", "/v1/users/ada", idhAdminToken, "")
	tag := read.header.Get("ETag")
	body := `{"roles":["viewer","editor"],"reason":"joins the editing team"}`

	if got := r.idhSend("PATCH", "/v1/users/ada", idhAdminToken, body); got.status != http.StatusPreconditionRequired {
		t.Fatalf("no If-Match: %d %s", got.status, got.body)
	}
	stale := r.idhSend("PATCH", "/v1/users/ada", idhAdminToken, body, "If-Match", `"0000"`)
	if stale.status != http.StatusPreconditionFailed || stale.code(t) != "conflict.version_mismatch" {
		t.Fatalf("a tag that is not current: %d %s", stale.status, stale.body)
	}
	if got := r.idhSend("PATCH", "/v1/users/ada", idhReaderToken, body, "If-Match", tag); got.status != http.StatusForbidden {
		t.Fatalf("a viewer changes roles: %d %s", got.status, got.body)
	}
	for name, bad := range map[string]string{
		"no roles":     `{"reason":"x"}`,
		"unknown role": `{"roles":["emperor"],"reason":"x"}`,
		"unknown key":  `{"roles":["viewer"],"reason":"x","password":"no"}`,
	} {
		if got := r.idhSend("PATCH", "/v1/users/ada", idhAdminToken, bad, "If-Match", tag); got.status != 422 {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}

	done := r.idhSend("PATCH", "/v1/users/ada", idhAdminToken, body, "If-Match", tag)
	if done.status != http.StatusOK {
		t.Fatalf("change: %d %s", done.status, done.body)
	}
	idhFits(t, "PATCH", "/v1/users/{user_id}", done)
	if done.header.Get("ETag") == tag || done.header.Get("ETag") == "" {
		t.Fatalf("a change must move the tag: %q -> %q", tag, done.header.Get("ETag"))
	}
	meta, _ := done.json(t)["meta"].(map[string]any)
	if before, _ := meta["roles_before"].([]any); len(before) != 1 || before[0] != "viewer" {
		t.Fatalf("the answer says the roles before: %s", done.body)
	}
	if again := r.idhSend("PATCH", "/v1/users/ada", idhAdminToken, body, "If-Match", tag); again.status != http.StatusPreconditionFailed {
		t.Fatalf("the old tag after the change: %d %s", again.status, again.body)
	}
	if own := r.idhSend("PATCH", "/v1/users/root", idhAdminToken, body, "If-Match", r.idhSend("GET", "/v1/users/root", idhAdminToken, "").header.Get("ETag")); own.status != http.StatusConflict {
		t.Fatalf("an administrator changes its own roles: %d %s", own.status, own.body)
	}
}

// [REQ-1912]
func TestADisabledUserIsTurnedOnAgainAndNoOneButAnAdministratorMay(t *testing.T) {
	r := idhNewRig(t, false)
	if off := r.idhSend("POST", "/v1/users/ada:disable", idhAdminToken, "", "Idempotency-Key", "wfb-key-000001"); off.status != 200 {
		t.Fatalf("disable: %d %s", off.status, off.body)
	}
	if got := r.idhSend("POST", "/v1/users/ada:enable", idhReaderToken, "", "Idempotency-Key", "wfb-key-000002"); got.status != http.StatusForbidden {
		t.Fatalf("a viewer turns a user on: %d %s", got.status, got.body)
	}
	if got := r.idhSend("POST", "/v1/users/ada:enable", idhAdminToken, ""); got.status != 400 || got.code(t) != "invalid_input.idempotency_key_required" {
		t.Fatalf("no Idempotency-Key: %d %s", got.status, got.body)
	}
	on := r.idhSend("POST", "/v1/users/ada:enable", idhAdminToken, "", "Idempotency-Key", "wfb-key-000003")
	if on.status != 200 || idhData(t, on)["state"] != "active" {
		t.Fatalf("enable: %d %s", on.status, on.body)
	}
	idhFits(t, "POST", "/v1/users/{user_id}:enable", on)
	if meta, _ := on.json(t)["meta"].(map[string]any); meta["tokens_ended"] == nil {
		t.Fatalf("the answer says how many tokens it ended: %s", on.body)
	}
	if got := r.idhSend("POST", "/v1/users/nobody:enable", idhAdminToken, "", "Idempotency-Key", "wfb-key-000004"); got.status != http.StatusNotFound {
		t.Fatalf("a user that does not exist: %d %s", got.status, got.body)
	}
}

// [REQ-1913]
func TestATokenOfAServiceAccountIsRotatedAndTheNewSecretIsShownOnceAndNeverLogged(t *testing.T) {
	r := idhNewRig(t, false)
	if got := r.idhSend("POST", "/v1/system-accounts", idhAdminToken, `{"name":"feed","roles":["ingester"]}`, "Idempotency-Key", "wfb-key-000010"); got.status != http.StatusCreated {
		t.Fatalf("make the account: %d %s", got.status, got.body)
	}
	issued := r.idhSend("POST", "/v1/tokens", idhAdminToken, `{"owner":"feed","roles":["ingester"],"expires_in_days":30}`, "Idempotency-Key", "wfb-key-000011")
	if issued.status != http.StatusCreated {
		t.Fatalf("issue: %d %s", issued.status, issued.body)
	}
	old := idhData(t, issued)["id"].(string)
	target := "/v1/system-accounts/feed:rotate-token"
	body := `{"token_id":"` + old + `","grace_seconds":3600}`

	if got := r.idhSend("POST", target, idhReaderToken, body, "Idempotency-Key", "wfb-key-000012"); got.status != http.StatusForbidden {
		t.Fatalf("a viewer rotates: %d %s", got.status, got.body)
	}
	for name, bad := range map[string]string{
		"no token id":      `{}`,
		"a grace too long": `{"token_id":"` + old + `","grace_seconds":604801}`,
		"a negative grace": `{"token_id":"` + old + `","grace_seconds":-1}`,
	} {
		if got := r.idhSend("POST", target, idhAdminToken, bad, "Idempotency-Key", "wfb-key-00002"+string(rune('0'+len(name)%10))); got.status != 422 {
			t.Errorf("%s: %d %s", name, got.status, got.body)
		}
	}
	done := r.idhSend("POST", target, idhAdminToken, body, "Idempotency-Key", "wfb-key-000013")
	if done.status != http.StatusCreated {
		t.Fatalf("rotate: %d %s", done.status, done.body)
	}
	idhFits(t, "POST", "/v1/system-accounts/{account_id}:rotate-token", done)
	data := idhData(t, done)
	secret, _ := data["token"].(string)
	if !strings.HasPrefix(secret, "pxm_") || data["id"] == old {
		t.Fatalf("the new token is shown with its secret: %s", done.body)
	}
	meta, _ := done.json(t)["meta"].(map[string]any)
	replaced, _ := meta["replaced"].(map[string]any)
	if replaced["id"] != old || replaced["replaced_by"] != data["id"] || meta["grace_seconds"] != float64(3600) {
		t.Fatalf("the answer names the old token and the grace: %s", done.body)
	}
	if strings.Contains(r.logs.String(), secret) {
		t.Fatalf("the secret of a token reached the log")
	}
	if got := r.idhSend("GET", "/v1/tokens/"+old, idhAdminToken, ""); strings.Contains(string(got.body), secret) {
		t.Fatalf("a read of the old token shows a secret: %s", got.body)
	}
	if got := r.idhSend("POST", "/v1/system-accounts/nobody:rotate-token", idhAdminToken, body, "Idempotency-Key", "wfb-key-000014"); got.status != http.StatusNotFound {
		t.Fatalf("an account that does not exist: %d %s", got.status, got.body)
	}
}

// [REQ-1923]
// The raw records and the masks are the one list that no cache may keep (ADR-0256): the answer says no-store and has no tag, and it says so on a refusal too,
// and a request that holds a tag is not told 304. (The answer with records is read in cmd/praxium, wfb_hooks_test.go.)
func TestTheRawRecordsAndTheMasksAreSentWithNoStoreAndNoTag(t *testing.T) {
	h := newHarness(t, "operator")
	for _, path := range []string{
		"/v1/kgs/main/sources/src_inventory/datasets/ds_servers/raw-records",
		"/v1/kgs/main/sources/src_inventory/datasets/ds_servers/field-masks",
	} {
		got := h.do(http.MethodGet, path, true, "If-None-Match", "*")
		if got.status == http.StatusNotModified || got.header.Get("Cache-Control") != "no-store" || got.header.Get("ETag") != "" {
			t.Errorf("%s: %d, Cache-Control %q, ETag %q", path, got.status, got.header.Get("Cache-Control"), got.header.Get("ETag"))
		}
	}
}
