package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of the routes that change the definitions (ADR-0175), over a real definitions service on a memory store. The
// subjects are made up. Every helper and type they add starts with dfc.

type dfcWho struct {
	kind  access.SubjectKind
	roles []access.Role
}

type dfcAuthn map[string]dfcWho

func (a dfcAuthn) Authenticate(token string) (access.Subject, error) {
	w, ok := a[token]
	if !ok {
		return access.Subject{}, kernel.Errorf(access.CodeTokenInvalid, "the token is not known")
	}
	return access.Subject{Kind: w.kind, ID: token, Roles: w.roles}, nil
}

type dfcEnv struct {
	t       *testing.T
	handler http.Handler
	logs    *bytes.Buffer
	svc     *definitions.Service
	v       *contract.Validator
	keys    int
	// ifMatch is sent as If-Match on the next calls when it is not empty.
	ifMatch string
}

// dfcLimits are the limits of the service of the next dfcNew; a test that sets them puts them back.
var dfcLimits definitions.Limits

// dfcEvents is the log of events of the server of the next dfcNew (nil: the server makes its own); a test that sets it puts it back.
var dfcEvents *events.Log

func dfcNew(t *testing.T, solo bool, changes func(*httpapi.DefinitionChanges)) *dfcEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs(), Limits: dfcLimits})
	if err != nil {
		t.Fatal(err)
	}
	ch := &httpapi.DefinitionChanges{Svc: svc}
	if changes != nil {
		changes(ch)
	}
	person := func(roles ...access.Role) dfcWho { return dfcWho{access.SubjectPerson, roles} }
	authn := dfcAuthn{
		"ed1": person(access.RoleEditor), "ed2": person(access.RoleEditor), "ap1": person(access.RoleApprover),
		"both": person(access.RoleEditor, access.RoleApprover), "steward": person(access.RoleApprover, access.RoleModelSteward),
		"admin": person(access.RoleAdmin), "adminap": person(access.RoleApprover, access.RoleAdmin), "viewer": person(access.RoleViewer),
		"ms": person(access.RoleModelSteward), "adminms": person(access.RoleModelSteward, access.RoleAdmin),
		"bot": {access.SubjectSystemAccount, []access.Role{access.RoleEditor, access.RoleApprover}},
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(),
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", Changes: httpapi.StaticChanges(ch), SoloApproval: solo, Events: dfcEvents})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &dfcEnv{t: t, handler: srv.Handler(), logs: logs, svc: svc, v: contractValidator(t)}
}

// call sends a request as a subject and checks the answer against the contract when it names the template.
func (e *dfcEnv) call(who, method, target, template, body string) (int, map[string]any) {
	e.t.Helper()
	e.keys++
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+who)
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/json")
	}
	if e.ifMatch != "" {
		req.Header.Set("If-Match", e.ifMatch)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "key-"+strings.Repeat("k", 8)+string(rune('a'+e.keys%26))+strings.Repeat("0", 8)+time.Duration(e.keys).String())
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	flat := map[string]string{}
	for k, v := range rec.Header() {
		flat[strings.ToLower(k)] = v[0]
	}
	if template != "" {
		if err := e.v.ValidateResponse(method, template, rec.Code, rec.Header().Get("Content-Type"), flat, rec.Body.Bytes()); err != nil {
			e.t.Fatalf("%s %s: %v\n%s", method, target, err, rec.Body.String())
		}
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func dfcData(m map[string]any) map[string]any  { d, _ := m["data"].(map[string]any); return d }
func dfcList(m map[string]any) []any           { d, _ := m["data"].([]any); return d }
func dfcStr(m map[string]any, k string) string { s, _ := m[k].(string); return s }

const (
	dfcBranches = "/v1/branches"
	dfcBatch    = "/v1/branches/{branch_id}/items:batch"
	dfcAction   = "/v1/proposals/{proposal_id}:"
)

// open opens a branch with a body and edits it; it gives the ids and the content hash.
func (e *dfcEnv) open(who, name string, changes string) (branch, proposal, hash string, version float64) {
	e.t.Helper()
	st, out := e.call(who, "POST", "/v1/branches", dfcBranches, `{"name":"`+name+`"}`)
	if st != 201 {
		e.t.Fatalf("open: %d %v", st, out)
	}
	d := dfcData(out)
	branch = dfcStr(d["branch"].(map[string]any), "branch_id")
	st, out = e.call(who, "POST", "/v1/branches/"+branch+"/items:batch", dfcBatch, `{"expect_version":1,"changes":`+changes+`}`)
	if st != 200 {
		e.t.Fatalf("edit: %d %v", st, out)
	}
	d = dfcData(out)
	p := d["proposal"].(map[string]any)
	return branch, dfcStr(p, "proposal_id"), dfcStr(p, "content_hash"), d["branch"].(map[string]any)["version"].(float64)
}

func (e *dfcEnv) review(who, proposal string) {
	e.t.Helper()
	if st, out := e.call(who, "POST", "/v1/proposals/"+proposal+":request-review", dfcAction+"request-review", `{}`); st != 200 {
		e.t.Fatalf("review: %d %v", st, out)
	}
}

func dfcPut(kind, name string) string {
	return `[{"kind":"` + kind + `","name":"` + name + `","schema_version":1,"body":{"v":1}}]`
}

// [REQ-119]
// A branch is opened, edited, put in review, approved by another person and merged through the routes, and the
// definitions hold the new set; reads show the branch and the proposal in their states.
func TestDfcABranchGoesToAMergedSetThroughTheRoutes(t *testing.T) {
	e := dfcNew(t, false, nil)
	branch, proposal, hash, _ := e.open("ed1", "first", dfcPut("note", "one"))
	e.review("ed1", proposal)
	st, out := e.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`)
	if st != 200 || dfcStr(dfcData(out), "state") != "approved" {
		t.Fatalf("approve: %d %v", st, out)
	}
	st, out = e.call("ed1", "POST", "/v1/proposals/"+proposal+":merge", dfcAction+"merge", `{}`)
	if d := dfcData(out); st != 200 || d["set_no"].(float64) != 1 || d["changed"] != true {
		t.Fatalf("merge: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", ""); st != 200 || dfcStr(dfcData(out), "state") != "merged" {
		t.Fatalf("read: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/branches?filter[state][equals]=merged", "/v1/branches", ""); st != 200 || len(out["data"].([]any)) != 1 {
		t.Fatalf("list: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/branches/"+branch, "/v1/branches/{branch_id}", ""); st != 200 || dfcData(out)["state"] != "merged" {
		t.Fatalf("get branch: %d %v", st, out)
	}
	if st, _ = e.call("viewer", "POST", "/v1/branches", "", `{"name":"x"}`); st != 403 {
		t.Fatalf("a viewer does not open a branch: %d", st)
	}
	if st, out = e.call("ed1", "POST", "/v1/branches/"+branch+"/items:batch", dfcBatch, `{"expect_version":1,"changes":[]}`); st != 409 && st != 412 {
		t.Fatalf("a merged branch is not edited: %d %v", st, out)
	}
}

// [REQ-128]
// The conflicts of a branch are listed before the merge; a stale branch is refused as stale, a change that does not fit as
// blocked with its conflicts, and a merged set the check refuses as blocked with its problems.
func TestDfcConflictsAreFoundBeforeAndAtTheMerge(t *testing.T) {
	check := func(items []definitions.ResolvedItem) []definitions.Problem {
		for _, it := range items {
			if it.Name == "forbidden" {
				return []definitions.Problem{{ItemID: it.ItemID, Code: "forbidden_name", Message: "this name is not allowed"}}
			}
		}
		return nil
	}
	e := dfcNew(t, false, func(c *httpapi.DefinitionChanges) {
		c.Check = func(_ context.Context, items []definitions.ResolvedItem) []definitions.Problem { return check(items) }
	})
	_, p0, h0, _ := e.open("ed1", "base", dfcPut("note", "base"))
	e.review("ed1", p0)
	e.call("ap1", "POST", "/v1/proposals/"+p0+":approve", "", `{"content_hash":"`+h0+`"}`)
	e.call("ed1", "POST", "/v1/proposals/"+p0+":merge", "", `{}`)

	// two branches open on D-1 add one name: the second fails to fit after the first merged
	b1, p1, h1, _ := e.open("ed1", "one", dfcPut("note", "same"))
	b2, p2, h2, _ := e.open("ed2", "two", dfcPut("note", "same"))
	e.review("ed1", p1)
	e.call("ap1", "POST", "/v1/proposals/"+p1+":approve", "", `{"content_hash":"`+h1+`"}`)
	e.call("ed1", "POST", "/v1/proposals/"+p1+":merge", "", `{}`)
	_ = b1
	st, out := e.call("viewer", "GET", "/v1/branches/"+b2+"/conflicts", "/v1/branches/{branch_id}/conflicts", "")
	// the conflicts are the list (ADR-0253); the sets they were judged between and whether anything stops the merge are in meta
	cs := dfcList(out)
	if meta, _ := out["meta"].(map[string]any); st != 200 || len(cs) != 1 || cs[0].(map[string]any)["class"] != "semantic" || meta["clear"] != false || meta["head_set_no"] == nil {
		t.Fatalf("conflicts: %d %v", st, out)
	}
	e.review("ed2", p2)
	e.call("ap1", "POST", "/v1/proposals/"+p2+":approve", "", `{"content_hash":"`+h2+`"}`)
	st, out = e.call("ed2", "POST", "/v1/proposals/"+p2+":merge", dfcAction+"merge", `{}`)
	if code := dfcStr(out, "code"); st != 409 || code != "blocked.proposal" {
		t.Fatalf("a change that does not fit is blocked: %d %v", st, out)
	}
	if st, out = e.call("viewer", "GET", "/v1/proposals/"+p2, "/v1/proposals/{proposal_id}", ""); st != 200 || len(dfcData(out)["blockers"].([]any)) != 1 {
		t.Fatalf("the proposal names its blockers: %d %v", st, out)
	}

	// the same item changed on both sides is stale
	set, _, _ := e.svc.Head(context.Background())
	items, _ := e.svc.SetItems(context.Background(), set.No)
	var id string
	for _, it := range items {
		if it.Name == "base" {
			id = it.ItemID
		}
	}
	_, p3, h3, _ := e.open("ed1", "edit-base", `[{"item_id":"`+id+`","schema_version":1,"body":{"v":2}}]`)
	_, p4, h4, _ := e.open("ed2", "edit-base-too", `[{"item_id":"`+id+`","schema_version":1,"body":{"v":3}}]`)
	for _, c := range [][2]string{{p3, h3}, {p4, h4}} {
		e.review("ed1", c[0])
		e.call("ap1", "POST", "/v1/proposals/"+c[0]+":approve", "", `{"content_hash":"`+c[1]+`"}`)
	}
	e.call("ed1", "POST", "/v1/proposals/"+p3+":merge", "", `{}`)
	if st, out = e.call("ed2", "POST", "/v1/proposals/"+p4+":merge", dfcAction+"merge", `{}`); st != 409 || dfcStr(out, "code") != "stale.branch_behind_trunk" {
		t.Fatalf("a stale branch is refused: %d %v", st, out)
	}

	// a merged set the check refuses
	_, p5, h5, _ := e.open("ed1", "bad", dfcPut("note", "forbidden"))
	e.review("ed1", p5)
	e.call("ap1", "POST", "/v1/proposals/"+p5+":approve", "", `{"content_hash":"`+h5+`"}`)
	if st, out = e.call("ed1", "POST", "/v1/proposals/"+p5+":merge", dfcAction+"merge", `{}`); st != 409 || dfcStr(out, "code") != "blocked.proposal" {
		t.Fatalf("the check blocks the merge: %d %v", st, out)
	}
}

// [REQ-218]
// An agent states the run and the person it acts for, which are kept on the branch; a person may not state them; an
// agent does not approve, and neither does the person it acted for or an author of the branch.
func TestDfcAnAgentIsRecordedAndNeverApprovesAndAnAuthorDoesNot(t *testing.T) {
	e := dfcNew(t, false, nil)
	if st, _ := e.call("ed1", "POST", "/v1/branches", "", `{"name":"x","agent_run_id":"run-1"}`); st != 422 {
		t.Fatalf("a person does not state a run: %d", st)
	}
	st, out := e.call("bot", "POST", "/v1/branches", dfcBranches, `{"name":"by-bot","agent_run_id":"run-9","on_behalf_of":"both"}`)
	if st != 201 {
		t.Fatalf("open as an agent: %d %v", st, out)
	}
	a := dfcData(out)["branch"].(map[string]any)["authors"].([]any)[0].(map[string]any)
	if a["kind"] != "agent" || a["agent_run_id"] != "run-9" || a["on_behalf_of"] != "both" {
		t.Fatalf("the run and the delegator are recorded: %v", a)
	}
	branch := dfcStr(dfcData(out)["branch"].(map[string]any), "branch_id")
	st, out = e.call("bot", "POST", "/v1/branches/"+branch+"/items:batch", dfcBatch, `{"expect_version":1,"changes":`+dfcPut("note", "n")+`,"agent_run_id":"run-9","on_behalf_of":"both"}`)
	proposal := dfcStr(dfcData(out)["proposal"].(map[string]any), "proposal_id")
	hash := dfcStr(dfcData(out)["proposal"].(map[string]any), "content_hash")
	e.review("ed1", proposal)
	approve := func(who string) (int, map[string]any) {
		return e.call(who, "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`)
	}
	if st, out = approve("bot"); st != 403 || dfcStr(out, "code") != "permission.role_missing" {
		t.Fatalf("an agent does not approve: %d %v", st, out)
	}
	if st, out = approve("both"); st != 403 || dfcStr(out, "code") != "permission.self_approval" {
		t.Fatalf("the person the agent acted for does not approve: %d %v", st, out)
	}
	if st, out = approve("ap1"); st != 200 {
		t.Fatalf("another person approves: %d %v", st, out)
	}
	// an author who edits and approves is refused too
	_, p2, h2, _ := e.open("both", "own", dfcPut("note", "own"))
	e.review("both", p2)
	if st, out = e.call("both", "POST", "/v1/proposals/"+p2+":approve", dfcAction+"approve", `{"content_hash":"`+h2+`"}`); st != 403 || dfcStr(out, "code") != "permission.self_approval" {
		t.Fatalf("an author does not approve: %d %v", st, out)
	}
}

// [REQ-163]
// The approver must hold the scope of every changed item, and an item of the organization standard is approved by the
// model steward.
func TestDfcTheApproverNeedsTheStandardRoleForTheOrganizationStandard(t *testing.T) {
	e := dfcNew(t, false, func(c *httpapi.DefinitionChanges) {
		c.Belongs = func(en definitions.BranchEntry) definitions.Belonging {
			return definitions.Belonging{OrgStandard: en.Kind == "overlay", Scopes: []definitions.ScopeRef{{Kind: "type", ID: en.Name}}}
		}
	})
	_, p, h, _ := e.open("ed1", "org", dfcPut("overlay", "server"))
	e.review("ed1", p)
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+p+":approve", dfcAction+"approve", `{"content_hash":"`+h+`"}`); st != 403 || dfcStr(out, "code") != "permission.role_missing" {
		t.Fatalf("an approver without the standard role: %d %v", st, out)
	}
	if st, out := e.call("steward", "POST", "/v1/proposals/"+p+":approve", dfcAction+"approve", `{"content_hash":"`+h+`"}`); st != 200 {
		t.Fatalf("the model steward approves: %d %v", st, out)
	}
	_, p2, h2, _ := e.open("ed1", "plain", dfcPut("note", "x"))
	e.review("ed1", p2)
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+p2+":approve", dfcAction+"approve", `{"content_hash":"`+h2+`"}`); st != 200 {
		t.Fatalf("an approver approves what is not of the standard: %d %v", st, out)
	}
}

// [REQ-236]
// With solo_approval on an author approves their own proposal, the approval is marked solo in the answer and in the
// audit line, and the readiness probe warns; off, none of it.
func TestDfcSoloApprovalIsMarkedAndWarned(t *testing.T) {
	ready := func(e *dfcEnv) map[string]any {
		_, out := e.call("viewer", "GET", "/v1/health/ready", "/v1/health/ready", "")
		return dfcData(out)
	}
	off := dfcNew(t, false, nil)
	if _, has := ready(off)["warnings"]; has {
		t.Fatal("no warning while solo_approval is off")
	}
	e := dfcNew(t, true, nil)
	if w, _ := ready(e)["warnings"].([]any); len(w) != 1 {
		t.Fatalf("the probe warns: %v", ready(e))
	}
	_, p, h, _ := e.open("both", "solo", dfcPut("note", "s"))
	e.review("both", p)
	st, out := e.call("both", "POST", "/v1/proposals/"+p+":approve", dfcAction+"approve", `{"content_hash":"`+h+`"}`)
	ap := dfcData(out)["approvals"].([]any)
	if st != 200 || len(ap) != 1 || ap[0].(map[string]any)["solo"] != true {
		t.Fatalf("solo approval: %d %v", st, out)
	}
	if !strings.Contains(e.logs.String(), `"event":"definition_approval_marks"`) || !strings.Contains(e.logs.String(), `"solo":true`) {
		t.Fatalf("the audit says solo: %s", e.logs.String())
	}
}

// [REQ-129]
// A revert is a new proposal after the head; what it would break is shown in a dry run and blocks it; only an admin goes
// ahead with an emergency reason, and the admin approves that proposal.
func TestDfcARevertIsBlockedByItsImpactUnlessTheAdminSaysEmergency(t *testing.T) {
	e := dfcNew(t, false, func(c *httpapi.DefinitionChanges) {
		c.Impact = func(_ context.Context, _ []definitions.ResolvedItem, entries []definitions.BranchEntry) []definitions.Impact {
			return []definitions.Impact{{ItemID: entries[0].ItemID, Code: "in_use", Message: "a source uses " + entries[0].ItemID}}
		}
	})
	_, p, h, _ := e.open("ed1", "one", dfcPut("note", "n"))
	e.review("ed1", p)
	e.call("ap1", "POST", "/v1/proposals/"+p+":approve", "", `{"content_hash":"`+h+`"}`)
	e.call("ed1", "POST", "/v1/proposals/"+p+":merge", "", `{}`)
	set, _, _ := e.svc.Head(context.Background())
	items, _ := e.svc.SetItems(context.Background(), set.No)
	_, p2, h2, _ := e.open("ed1", "two", `[{"item_id":"`+items[0].ItemID+`","schema_version":1,"body":{"v":2}}]`)
	e.review("ed1", p2)
	e.call("ap1", "POST", "/v1/proposals/"+p2+":approve", "", `{"content_hash":"`+h2+`"}`)
	e.call("ed1", "POST", "/v1/proposals/"+p2+":merge", "", `{}`)

	restores := "/v1/definition-sets/1/restores"
	tmpl := "/v1/definition-sets/{set_no}/restores"
	st, out := e.call("ed1", "POST", restores, tmpl, `{"dry_run":true}`)
	if d := dfcData(out); st != 200 || len(d["impacts"].([]any)) != 1 || len(d["items"].([]any)) != 1 || d["branch"] != nil {
		t.Fatalf("dry run: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", restores, tmpl, `{}`); st != 409 || dfcStr(out, "code") != "blocked.proposal" {
		t.Fatalf("blocked: %d %v", st, out)
	}
	if st, out = e.call("ed1", "POST", restores, tmpl, `{"emergency_reason":"flood"}`); st != 403 {
		t.Fatalf("an editor has no emergency: %d %v", st, out)
	}
	st, out = e.call("admin", "POST", restores, tmpl, `{"emergency_reason":"flood"}`)
	prop := dfcData(out)["proposal"].(map[string]any)
	if st != 201 || prop["emergency_reason"] != "flood" || prop["origin"] != "restore" {
		t.Fatalf("emergency revert: %d %v", st, out)
	}
	id := dfcStr(prop, "proposal_id")
	e.review("admin", id)
	st, out = e.call("admin", "POST", "/v1/proposals/"+id+":approve", dfcAction+"approve", `{"content_hash":"`+dfcStr(prop, "content_hash")+`"}`)
	ap := dfcData(out)["approvals"].([]any)
	if st != 200 || ap[0].(map[string]any)["emergency"] != true {
		t.Fatalf("the admin approves the emergency revert: %d %v", st, out)
	}
	st, out = e.call("admin", "POST", "/v1/proposals/"+id+":merge", dfcAction+"merge", `{}`)
	if d := dfcData(out); st != 200 || d["set_no"].(float64) != 3 {
		t.Fatalf("the revert makes the third set: %d %v", st, out)
	}
}
