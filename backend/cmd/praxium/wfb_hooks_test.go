package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The end-to-end tests of the keys of the webhooks and of the raw records (ADR-0256): a real server on PostgreSQL with users and tokens, a source read from a
// made-up product on the loopback, and nothing but REST after the first administrator. Every helper starts with wfb.

// wfbSourceJSON is a source of one dataset whose columns are of every kind the masking tells apart, and the webhooks given.
func wfbSourceJSON(base, hooks string) string { return wfbSourceJSONOf("src_api", base, hooks, "") }

// wfbSourceJSONOf is wfbSourceJSON for a source of the id given, with members more of the source (such as "windows": [...],) put in front of the rest.
func wfbSourceJSONOf(id, base, hooks, more string) string {
	return fmt.Sprintf(`{"version":1,"id":%q,%s"adapter":"http","connection":{"base_url":%q,"requests_per_second":200,"auth":{"kind":"none"}},
	  "reads":[{"id":"rd_servers","steps":[{"id":"list","request":{"path":"/servers"},"items":"items"}]}],
	  "datasets":[{"id":"ds_servers","read":"rd_servers","step":"list","natural_key":["asset_id"],"columns":[
	    {"name":"asset_id","paths":["Id"],"sensitivity":"open"},{"name":"serial_number","paths":["Serial"],"sensitivity":"open"},
	    {"name":"manufacturer","value":"Acme","sensitivity":"open"},{"name":"rack","paths":["Rack"],"sensitivity":"restricted"},
	    {"name":"owner_contact","paths":["Owner"],"sensitivity":"confidential"},{"name":"api_token","paths":["ApiToken"]},{"name":"memo","paths":["Memo"]}]}],
	  "webhooks":[%s]}`, id, more, base, hooks)
}

// wfbKeyHooks are the two webhooks of the source the keys are tried on: a signature and a token in the query.
const wfbKeyHooks = `{"id":"alerts","kind":"signal","auth":{"type":"hmac","profile":"standard_webhooks"}},{"id":"poke","kind":"signal","auth":{"type":"url_token"}}`

// wfbRig is a server with source ingestion on PostgreSQL, the source of wfbSourceJSON defined, and the first administrator.
type wfbRig struct {
	*athServer
	r    *srkRig
	root string
	wkey string
	// base is the address of the made-up product the source is read from.
	base string
}

func wfbSourceRig(t *testing.T) *wfbRig { return wfbSourceRigOf(t, wfbKeyHooks, false) }

// wfbSourceRigOf is wfbSourceRig for a source that declares the webhooks given (the JSON of the members of its webhooks). The servers of the tests keep a fixed
// clock; a server that checks the time of signed calls and reads the definitions anew as time goes by needs the system's (realClock).
func wfbSourceRigOf(t *testing.T, hooks string, realClock bool) *wfbRig {
	t.Helper()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path != "/servers" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[` +
			`{"Id":"SV1","Serial":"sn-1","Rack":"RK-7","Owner":"ops-1@example.test","ApiToken":"tok-live-1","Memo":"first"},` +
			`{"Id":"SV2","Serial":"sn-2","Rack":"RK-8","Owner":"ops-2@example.test","ApiToken":"tok-live-2","Memo":"second"}]}`))
	}))
	t.Cleanup(api.Close)
	r := srkNewRig(t)
	host := "127.0.0.1:" + strconv.Itoa(api.Listener.Addr().(*net.TCPAddr).Port)
	if err := os.MkdirAll(r.e.dataDir, 0o700); err != nil { // the folder of the definitions is there before the server starts (a start condition, not a REST matter)
		t.Fatal(err)
	}
	path := dsnFile(t, pgstore.NewTestDatabase(t))
	root := wfbBootstrapPG(t, path)
	wkey := filepath.Join(r.e.cfgDir, "hooks", "webhook.key")
	s := athServeTuned(t, []string{"-store", "postgres", "-store-dsn-file", path, "-store-data-dir", r.e.dataDir}, nil, nil,
		func(d *wiring) {
			d.open = systemOpen
			// as irwServeWith: with the clock standing still the bucket of the rate never fills again, and the waits of these tests ask over and over
			d.callLimits = httpapi.Limits{PerSecond: -1}
			if realClock {
				d.clock = kernel.SystemClock{}
			}
		},
		"-source-ingestion", "-secrets-key-file", r.keyFile, "-webhook-key-file", wkey, "-instance-name", "wfb-0", "-solo-approval", "-definitions-poll", "0")
	// the source and its mapping are defined over REST: a new source is a change of the highest grade, which two approvers merge (one of them an administrator who also
	// holds the role of an approver)
	editor := wfbUser(t, s.endpoint, root, "ed", "editor", "operator")
	boss := wfbUser(t, s.endpoint, root, "boss", "admin", "approver")
	peer := wfbUser(t, s.endpoint, root, "peer", "approver")
	wfbDefine(t, s.endpoint, "/v1/source-definitions", wfbSourceJSON("http://"+host, hooks), editor, boss, peer)
	wfbDefine(t, s.endpoint, "/v1/mapping-definitions", impMapping("src_api", impFeed("f_src_api", "ds_servers")), editor, boss, peer)
	return &wfbRig{athServer: s, r: r, root: root, wkey: wkey, base: "http://" + host}
}

// [REQ-1916] [REQ-1917] [REQ-1918] [REQ-1919] [REQ-1925] [REQ-1929]
// The keys of the webhooks over REST from a new installation: the list shows the webhooks the source declares with no value, a key is issued once with its
// value shown that once, rotated, one of its versions retired and the key deleted by its tag, the commands of `praxium secret` and the routes see the same
// key, a caller without the role is refused with the roles it lacks, an auditor reads and may not change, and no value is in the log of the server.
func TestWfbTheKeysOfTheWebhooksAreMadeAndReadOverRestAndByTheSameCommands(t *testing.T) {
	rig := wfbSourceRig(t)
	ep, root := rig.endpoint, rig.root
	view := wfbUser(t, ep, root, "vera", "viewer")
	audi := wfbUser(t, ep, root, "audi", "auditor")
	base := "/v1/sources/src_api/webhook-keys"

	wfbRefusedForRoles(t, "a viewer lists the keys", wfbCall(t, ep, "GET", base, view, ""))
	list := wfbCall(t, ep, "GET", base, root, "")
	wfbWant(t, "list", list, 200)
	rows, _ := list.at("data").([]any)
	if len(rows) != 2 || list.at("meta") == nil || list.header.Get("ETag") == "" {
		t.Fatalf("the list holds the two webhooks the source declares, with its meta and tag: %s", list.text)
	}
	for _, row := range rows {
		if m := row.(map[string]any); m["state"] != "not_issued" || m["version"] != nil {
			t.Fatalf("no key yet: %v", m)
		}
	}
	wfbWant(t, "an auditor lists", wfbCall(t, ep, "GET", base, audi, ""), 200)
	wfbRefusedForRoles(t, "an auditor issues", wfbCall(t, ep, "POST", base, audi, `{"webhook_id":"alerts"}`))
	wfbWant(t, "a source that does not exist", wfbCall(t, ep, "GET", "/v1/sources/nothing/webhook-keys", root, ""), http.StatusNotFound)
	wfbWant(t, "a webhook the source does not declare", wfbCall(t, ep, "POST", base, root, `{"webhook_id":"nope"}`), http.StatusNotFound)
	wfbWant(t, "no webhook id", wfbCall(t, ep, "POST", base, root, `{}`), 422)

	issued := wfbCall(t, ep, "POST", base, root, `{"webhook_id":"alerts"}`)
	wfbWant(t, "issue", issued, http.StatusCreated)
	first, _ := issued.at("data", "secret").(string)
	if !strings.HasPrefix(first, "whsec_") || issued.at("data", "version") != float64(1) || issued.at("data", "key_file_created") != true || issued.header.Get("ETag") == "" {
		t.Fatalf("the first key with its value, its version and the key file made: %s", issued.text)
	}
	if _, err := os.Stat(rig.wkey); err != nil {
		t.Fatalf("the webhook key file the server was given: %v", err)
	}
	wfbWant(t, "a second issue", wfbCall(t, ep, "POST", base, root, `{"webhook_id":"alerts"}`), http.StatusConflict)
	one := wfbCall(t, ep, "GET", base+"/alerts", root, "")
	wfbWant(t, "read one", one, 200)
	if strings.Contains(one.text, first) || one.at("data", "state") != "active" || one.at("data", "proof") != "hmac" {
		t.Fatalf("a read of a key holds no value: %s", one.text)
	}
	wfbWant(t, "a webhook that has no key", wfbCall(t, ep, "DELETE", base+"/poke", root, "", "If-Match", `"x"`), http.StatusNotFound)

	rotated := wfbCall(t, ep, "POST", base+"/alerts:rotate", root, "")
	wfbWant(t, "rotate", rotated, http.StatusCreated)
	second, _ := rotated.at("data", "secret").(string)
	if second == "" || second == first || rotated.at("data", "version") != float64(2) {
		t.Fatalf("the rotation: %s", rotated.text)
	}
	wfbRefusedForRoles(t, "a viewer rotates", wfbCall(t, ep, "POST", base+"/alerts:rotate", view, ""))
	retired := wfbCall(t, ep, "POST", base+"/alerts/versions/1:retire", root, "")
	wfbWant(t, "retire the old version", retired, 200)
	if vs, _ := retired.at("data", "versions").([]any); len(vs) != 2 || vs[0].(map[string]any)["retired_at"] == nil || retired.at("data", "version") != float64(2) {
		t.Fatalf("version 1 is retired and version 2 is in use: %s", retired.text)
	}
	wfbWant(t, "a version that does not exist", wfbCall(t, ep, "POST", base+"/alerts/versions/9:retire", root, ""), http.StatusNotFound)

	// the command and the routes are one: a key the command rotates is the key the route reads
	code, out, errOut := rig.r.e.secRun("", "webhook-rotate", "src_api/alerts", "-data-dir", rig.r.e.dataDir, "-secrets-key-file", rig.wkey, "--json")
	if code != exitOK || !strings.Contains(out, `"version": 3`) && !strings.Contains(out, `"version":3`) {
		t.Fatalf("the command rotates the key the server made: %d %s %s", code, out, errOut)
	}
	third := wfbCall(t, ep, "GET", base+"/alerts", root, "")
	if third.at("data", "version") != float64(3) {
		t.Fatalf("the route sees the version the command made: %s", third.text)
	}
	if code, _, _ := rig.r.e.secRun("", "webhook-issue", "src_api/poke", "-kind", "url_token", "-data-dir", rig.r.e.dataDir, "-secrets-key-file", rig.wkey); code != exitOK {
		t.Fatalf("the command issues a key")
	}
	if poke := wfbCall(t, ep, "GET", base+"/poke", root, ""); poke.at("data", "state") != "active" {
		t.Fatalf("the route reads the key the command issued: %s", poke.text)
	}

	// delete by the tag
	tag := third.header.Get("ETag")
	wfbWant(t, "no If-Match", wfbCall(t, ep, "DELETE", base+"/alerts", root, ""), http.StatusPreconditionRequired)
	wfbWant(t, "a stale tag", wfbCall(t, ep, "DELETE", base+"/alerts", root, "", "If-Match", `"0000"`), http.StatusPreconditionFailed)
	wfbRefusedForRoles(t, "a viewer deletes", wfbCall(t, ep, "DELETE", base+"/alerts", view, "", "If-Match", tag))
	wfbWant(t, "delete", wfbCall(t, ep, "DELETE", base+"/alerts", root, "", "If-Match", tag), 200)
	if gone := wfbCall(t, ep, "GET", base+"/alerts", root, ""); gone.at("data", "state") != "not_issued" {
		t.Fatalf("the webhook has no key after the delete: %s", gone.text)
	}
	again := wfbCall(t, ep, "POST", base, root, `{"webhook_id":"alerts"}`)
	wfbWant(t, "a key after a delete", again, http.StatusCreated)

	// the audit says what was done and holds no value; neither does the log
	audit := wfbCall(t, ep, "GET", "/v1/audit-records?limit=200", root, "")
	wfbWant(t, "the audit", audit, 200)
	for _, event := range []string{"webhook_key_issued", "webhook_key_rotated", "webhook_key_version_retired", "webhook_key_deleted"} {
		if !strings.Contains(audit.text, event) {
			t.Errorf("the audit has no %s", event)
		}
	}
	for _, secret := range []string{first, second, again.at("data", "secret").(string)} {
		raw := strings.TrimPrefix(secret, "whsec_")
		if strings.Contains(audit.text, raw) || strings.Contains(rig.stderr(), raw) || strings.Contains(list.text, raw) {
			t.Fatalf("a value of a key is in the audit, the log or a list")
		}
	}
}

// wfbDefine makes a definition as a proposal of the author, approved by each approver in turn and merged by the author when the approvals do not merge it.
func wfbDefine(t *testing.T, ep, path, body, author string, approvers ...string) {
	t.Helper()
	made := wfbCall(t, ep, "POST", path, author, body)
	if made.status == http.StatusCreated {
		return
	}
	wfbWant(t, "propose "+path, made, http.StatusAccepted)
	id, _ := made.at("data", "proposal_id").(string)
	seen := wfbCall(t, ep, "GET", "/v1/proposals/"+id, author, "")
	wfbWant(t, "read "+id, seen, 200)
	for _, who := range approvers {
		if now := wfbCall(t, ep, "GET", "/v1/proposals/"+id, author, ""); now.at("data", "state") != "in_review" {
			break // the grade of the change asks for fewer approvals
		}
		wfbWant(t, "approve "+id, wfbCall(t, ep, "POST", "/v1/proposals/"+id+":approve", who, fmt.Sprintf(`{"content_hash":%q}`, seen.at("data", "content_hash"))), 200)
	}
	if got := wfbCall(t, ep, "GET", "/v1/proposals/"+id, author, ""); got.at("data", "state") != "merged" {
		wfbWant(t, "merge "+id, wfbCall(t, ep, "POST", "/v1/proposals/"+id+":merge", author, `{}`), 200)
	}
}

// wfbSync runs the source in the KG and waits for the run to end.
func wfbSync(t *testing.T, ep, token string) {
	t.Helper()
	started := wfbCall(t, ep, "POST", "/v1/sync-runs", token, `{"kg":"main","source_id":"src_api","accept":["first_apply"]}`)
	wfbWant(t, "start the run", started, http.StatusAccepted)
	id, _ := started.at("data", "id").(string)
	wfbWaitRun(t, ep, token, id)
}

// wfbWaitRun waits for a run to end well; a run that waits for a person (a first run of a source with a change of the highest grade) is confirmed.
func wfbWaitRun(t *testing.T, ep, token, id string) {
	t.Helper()
	var got wfbReply
	confirmed := false
	for i := 0; i < 100; i++ {
		got = wfbCall(t, ep, "GET", "/v1/sync-runs/"+id, token, "")
		if got.at("data", "stage") == "awaiting_confirmation" && !confirmed {
			if r := wfbCall(t, ep, "POST", "/v1/sync-runs/"+id+":confirm", token, ""); r.status != http.StatusOK && r.status != http.StatusAccepted {
				t.Fatalf("confirm the run: %d %s", r.status, r.text)
			}
			confirmed = true
		}
		if stage, _ := got.at("data", "stage").(string); got.status == 200 && (stage == "succeeded" || stage == "failed" || stage == "canceled" || stage == "discarded") {
			if stage != "succeeded" {
				t.Fatalf("the run: %s", got.text)
			}
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("the run %s did not end: %d %s", id, got.status, got.text)
}

// wfbFieldValues reads a record of the answer as name to (value, reason).
func wfbFieldValues(t *testing.T, r wfbReply, i int) map[string][2]any {
	t.Helper()
	rows, _ := r.at("data").([]any)
	if i >= len(rows) {
		t.Fatalf("no record %d: %s", i, r.text)
	}
	out := map[string][2]any{}
	for _, f := range rows[i].(map[string]any)["fields"].([]any) {
		m := f.(map[string]any)
		out[m["name"].(string)] = [2]any{m["value"], m["reason"]}
	}
	return out
}

// [REQ-1920] [REQ-1921] [REQ-1922] [REQ-1923] [REQ-1925] [REQ-1926]
// The raw records over REST from a new installation: the run is started over REST, and the records it received are read with the cells each caller may read
// and the reason for each cell it may not (above the limit of its grants, no declaration, a name of a secret). A role without the right to inspect a source
// is refused, a caller whose grants reach part of the KG only is refused, a source or a KG out of scope is not found, the list of the masks says what the
// values are and no value of a masked cell is in any answer, and every read is in the audit.
func TestWfbTheRawRecordsAreReadOverRestWithTheMasksOfTheCaller(t *testing.T) {
	rig := wfbSourceRig(t)
	ep, root := rig.endpoint, rig.root
	ops := wfbUser(t, ep, root, "ops", "operator")
	lead := wfbUser(t, ep, root, "lead", "operator")
	cond := wfbUser(t, ep, root, "cond", "operator")
	view := wfbUser(t, ep, root, "vera", "viewer")
	grant := func(subject, role, scope, grade string) {
		t.Helper()
		body := fmt.Sprintf(`{"subject_id":%q,"role":%q,"scope":%s,"max_grade":%q,"reason":"reads the raw records"}`, subject, role, scope, grade)
		wfbWant(t, "grant to "+subject, wfbCall(t, ep, "POST", "/v1/grants", root, body), http.StatusCreated)
	}
	edi := wfbUser(t, ep, root, "edi", "editor")
	grant("lead", "operator", `{"kgs":["main"]}`, "confidential")
	grant("edi", "editor", `{"kgs":["main"]}`, "confidential")
	grant("cond", "operator", `{"kgs":["main"],"object_conditions":{"org.team":["red"]}}`, "open")
	wfbSync(t, ep, ops)

	path := "/v1/kgs/main/sources/src_api/datasets/ds_servers/raw-records"
	// an operator with no grants of its own reads the KG at the open level
	got := wfbCall(t, ep, "GET", path, ops, "")
	wfbWant(t, "an operator reads", got, 200)
	if rows, _ := got.at("data").([]any); len(rows) != 2 || got.at("meta", "kg_alias") != "main" || got.at("meta", "kg") == nil {
		t.Errorf("two records and the KG named: %s", got.text)
	}
	if got.header.Get("Cache-Control") != "no-store" || got.header.Get("ETag") != "" {
		t.Errorf("the raw records are kept by no cache and have no tag, the headers say %q and %q", got.header.Get("Cache-Control"), got.header.Get("ETag"))
	}
	if again := wfbCall(t, ep, "GET", path, ops, "", "If-None-Match", "*"); again.status != 200 || again.header.Get("Cache-Control") != "no-store" {
		t.Errorf("a tag is not asked and not answered (no 304): %d %q", again.status, again.header.Get("Cache-Control"))
	}
	cells := wfbFieldValues(t, got, 0)
	for name, want := range map[string][2]any{"asset_id": {"SV1", nil}, "serial_number": {"sn-1", nil}, "manufacturer": {"Acme", nil},
		"rack": {nil, "sensitivity_above_limit"}, "owner_contact": {nil, "sensitivity_above_limit"}, "api_token": {nil, "secret_name"}, "memo": {nil, "undeclared_column"}} {
		if cells[name] != want {
			t.Errorf("the cell %s for an operator with no grant: %v, want %v", name, cells[name], want)
		}
	}
	for _, hidden := range []string{"RK-7", "ops-1@example.test", "tok-live-1", "first"} {
		if strings.Contains(got.text, hidden) {
			t.Errorf("the value %q of a masked cell is in the answer", hidden)
		}
	}
	// a grant to the grade confidential reads what is declared up to it, and still not a secret's name or a column nobody judged
	more := wfbFieldValues(t, wfbCall(t, ep, "GET", path, lead, ""), 0)
	if more["rack"][0] != "RK-7" || more["owner_contact"][0] != "ops-1@example.test" || more["api_token"][1] != "secret_name" || more["memo"][1] != "undeclared_column" {
		t.Errorf("the cells for a grant of confidential: %v", more)
	}
	// the raw records follow the grade of the caller, as every read of the KG does (an editor whose grant reaches confidential reads the restricted and the
	// confidential columns the declaration names); the sample of the source is a preview for exploring it and stays at the lowest grade, whoever asks
	editor := wfbCall(t, ep, "GET", path, edi, "")
	wfbWant(t, "an editor with a grant of confidential reads", editor, 200)
	if cells := wfbFieldValues(t, editor, 0); cells["rack"][0] != "RK-7" || cells["owner_contact"][0] != "ops-1@example.test" || cells["api_token"][1] != "secret_name" || cells["memo"][1] != "undeclared_column" {
		t.Errorf("the cells for an editor with a grant of confidential: %v", cells)
	}
	sample := wfbCall(t, ep, "POST", "/v1/sources/src_api:introspect", edi, `{"dataset_id":"ds_servers"}`)
	wfbWant(t, "the sample of the same source", sample, 200)
	for _, shown := range []string{"RK-7", "ops-1@example.test", "tok-live-1"} {
		if strings.Contains(sample.text, shown) {
			t.Errorf("the sample shows %q, which the lowest grade does not read", shown)
		}
	}
	if !strings.Contains(sample.text, "***") || !strings.Contains(sample.text, "sn-1") {
		t.Errorf("the sample shows the open columns and ***, not the others: %s", sample.text)
	}
	// the page and its cursor
	page := wfbCall(t, ep, "GET", path+"?limit=1", ops, "")
	wfbWant(t, "a page", page, 200)
	next, _ := page.at("meta", "result_complete", "next_cursor").(string)
	if rows, _ := page.at("data").([]any); len(rows) != 1 || next == "" {
		t.Fatalf("a page of one with a cursor: %s", page.text)
	}
	last := wfbCall(t, ep, "GET", path+"?limit=1&cursor="+next, ops, "")
	if rows, _ := last.at("data").([]any); last.status != 200 || len(rows) != 1 || wfbFieldValues(t, last, 0)["asset_id"][0] != "SV2" {
		t.Fatalf("the next page: %s", last.text)
	}
	wfbWant(t, "a cursor of another list", wfbCall(t, ep, "GET", path+"?limit=1&cursor="+next+"x", ops, ""), 400)

	// who is refused
	denied := wfbCall(t, ep, "GET", path, view, "")
	wfbRefusedForRoles(t, "a viewer", denied)
	if denied.header.Get("Cache-Control") != "no-store" {
		t.Errorf("a refusal is kept by no cache either: %q", denied.header.Get("Cache-Control"))
	}
	part := wfbCall(t, ep, "GET", path, cond, "")
	wfbWant(t, "a grant of part of the KG", part, http.StatusForbidden)
	if part.at("code") != "permission.not_in_scope" || part.at("params", "reason") != "no_whole_read" || strings.Contains(part.text, "RK-7") {
		t.Fatalf("part of the KG only: %s", part.text)
	}
	wfbWant(t, "a source that does not exist", wfbCall(t, ep, "GET", "/v1/kgs/main/sources/nothing/datasets/ds_servers/raw-records", ops, ""), http.StatusNotFound)
	wfbWant(t, "a KG that does not exist", wfbCall(t, ep, "GET", "/v1/kgs/nowhere/sources/src_api/datasets/ds_servers/raw-records", ops, ""), http.StatusNotFound)
	wfbWant(t, "a dataset that does not exist", wfbCall(t, ep, "GET", "/v1/kgs/main/sources/src_api/datasets/nothing/raw-records", ops, ""), http.StatusNotFound)

	// the masks are what each caller reads, said in words and without a value
	masks := wfbCall(t, ep, "GET", "/v1/kgs/main/sources/src_api/datasets/ds_servers/field-masks", ops, "")
	wfbWant(t, "masks", masks, 200)
	if masks.header.Get("Cache-Control") != "no-store" || masks.header.Get("ETag") != "" {
		t.Errorf("the masks are kept by no cache and have no tag: %q %q", masks.header.Get("Cache-Control"), masks.header.Get("ETag"))
	}
	byName := wfbMaskRows(masks)
	if len(byName) != 7 || byName["rack"]["reason"] != "sensitivity_above_limit" || byName["asset_id"]["masked"] != false || byName["api_token"]["reason"] != "secret_name" {
		t.Fatalf("the masks of an operator: %s", masks.text)
	}
	leadMasks := wfbMaskRows(wfbCall(t, ep, "GET", "/v1/kgs/main/sources/src_api/datasets/ds_servers/field-masks", lead, ""))
	if leadMasks["rack"]["masked"] != false || leadMasks["owner_contact"]["masked"] != false || leadMasks["memo"]["reason"] != "undeclared_column" || leadMasks["api_token"]["reason"] != "secret_name" {
		t.Fatalf("the masks of a grant of confidential: %v", leadMasks)
	}
	// a column the declaration says nothing of is told to be undeclared (no sensitivity), never open
	if byName["memo"]["sensitivity"] != nil || byName["memo"]["reason"] != "undeclared_column" || byName["rack"]["sensitivity"] != "restricted" || byName["asset_id"]["sensitivity"] != "open" {
		t.Errorf("the sensitivity the declaration gives, and none for a column it does not judge: %v %v %v", byName["memo"], byName["rack"], byName["asset_id"])
	}
	// the list of the masks holds names and words, so a caller who may not read the values (a viewer holds no right to inspect the source, and the records are refused to
	// it) reads it all the same
	viewMasks := wfbCall(t, ep, "GET", "/v1/kgs/main/sources/src_api/datasets/ds_servers/field-masks", view, "")
	wfbWant(t, "masks for a viewer", viewMasks, 200)
	if rows, _ := viewMasks.at("data").([]any); len(rows) != 7 {
		t.Errorf("the viewer reads the seven columns: %s", viewMasks.text)
	}
	for _, v := range []string{"RK-7", "ops-1@example.test", "tok-live-1", "sn-1", "SV1"} {
		if strings.Contains(viewMasks.text, v) {
			t.Errorf("a value %q is in the masks a viewer reads", v)
		}
	}

	audit := wfbCall(t, ep, "GET", "/v1/audit-records?limit=200", root, "")
	if strings.Count(audit.text, "read_raw_data") < 2 {
		t.Errorf("the reads of raw records are in the audit: %s", audit.text)
	}
	for _, v := range []string{"RK-7", "ops-1@example.test", "tok-live-1"} {
		if strings.Contains(audit.text, v) || strings.Contains(rig.stderr(), v) {
			t.Errorf("the value %q of a cell is in the audit or the log", v)
		}
	}
}

// wfbMaskRows reads the list of the masks as the rows by the name of the column.
func wfbMaskRows(r wfbReply) map[string]map[string]any {
	out := map[string]map[string]any{}
	rows, _ := r.at("data").([]any)
	for _, row := range rows {
		m := row.(map[string]any)
		out[m["name"].(string)] = m
	}
	return out
}
