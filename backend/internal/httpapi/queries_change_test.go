package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The saved queries are saved by a proposal of the definitions (ADR-0208, REQ-592). Every name these tests add starts with qc.

// qcFake is a service of saved queries whose queries are items of a definition store: it plans a save as the change of an item, and follows the items of the
// head of the store into its table when it is told to (as the table of the real service follows the main line).
type qcFake struct {
	*qrFake
	svc       *definitions.Service
	proposing bool
	follows   int
}

func (f *qcFake) PlanSavedQuery(ctx context.Context, id string, in httpapi.SavedQueryInput) (httpapi.SavedQueryPlan, error) {
	if !f.proposing {
		return httpapi.SavedQueryPlan{}, httpapi.ErrSavedQueryNotProposed
	}
	v, _ := f.CheckSavedQuery(ctx, in)
	if len(v.Problems) > 0 {
		return httpapi.SavedQueryPlan{}, &httpapi.QueryInvalid{Problems: v.Problems}
	}
	var doc struct{ ID string }
	_ = json.Unmarshal(in.Doc, &doc)
	body, _ := definitions.NormalizeBody(in.Doc)
	plan := httpapi.SavedQueryPlan{Name: doc.ID, Body: body, Title: "saved query " + doc.ID, New: id == ""}
	if head, ok, _ := f.svc.Head(ctx); ok {
		items, _ := f.svc.SetItems(ctx, head.No)
		for _, it := range items {
			if it.ItemID == "sq."+doc.ID {
				plan.Unchanged = string(it.Body) == string(body)
			}
		}
	}
	return plan, nil
}

func (f *qcFake) PlanDeleteSavedQuery(_ context.Context, id string) (httpapi.SavedQueryPlan, error) {
	return httpapi.SavedQueryPlan{Name: id, Remove: true, Title: "remove the saved query " + id}, nil
}

// FollowSavedQueries makes the table hold the saved queries of the head.
func (f *qcFake) FollowSavedQueries(ctx context.Context) error {
	f.follows++
	head, ok, err := f.svc.Head(ctx)
	if err != nil || !ok {
		return err
	}
	items, err := f.svc.SetItems(ctx, head.No)
	if err != nil {
		return err
	}
	for id := range f.saved {
		delete(f.saved, id)
	}
	for _, it := range items {
		if it.Kind != definitions.KindSavedQuery {
			continue
		}
		f.saved[it.Name] = httpapi.SavedQueryInfo{Doc: it.Body, ID: it.Name, Revision: it.RevNo, Status: "ok", CheckedAt: qrAt, CreatedAt: qrAt, UpdatedAt: qrAt, MinGrade: "open",
			Problems: []httpapi.QueryProblem{}}
	}
	return nil
}

func qcNew(t *testing.T, solo bool) (*dfcEnv, *qcFake) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	ch := &httpapi.DefinitionChanges{Svc: svc, Assess: func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
		return proposalcheck.Assess(proposalcheck.Input{Entries: entries}), nil
	}}
	person := func(roles ...access.Role) dfcWho { return dfcWho{access.SubjectPerson, roles} }
	authn := dfcAuthn{"ed1": person(access.RoleEditor), "ap1": person(access.RoleApprover), "both": person(access.RoleEditor, access.RoleApprover),
		"bot": {access.SubjectSystemAccount, []access.Role{access.RoleEditor, access.RoleApprover}}}
	f := &qcFake{qrFake: qrNew(), svc: svc, proposing: true}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: authn, Clock: clock, IDs: kernel.NewSequentialIDs(), SavedQueries: f,
		Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test", Changes: httpapi.StaticChanges(ch), SoloApproval: solo, KGs: mainKGSource(t, reg)})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &dfcEnv{t: t, handler: srv.Handler(), logs: logs, svc: svc, v: contractValidator(t)}, f
}

func qcHead(t *testing.T, e *dfcEnv) []string {
	t.Helper()
	head, ok, err := e.svc.Head(context.Background())
	if err != nil || !ok {
		return nil
	}
	items, _ := e.svc.SetItems(context.Background(), head.No)
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ItemID)
	}
	return ids
}

const (
	qcSaved  = "/v1/saved-queries"
	qcByID   = "/v1/saved-queries/{query_id}"
	qcTarget = "/v1/saved-queries/servers-in-rack"
)

// [REQ-592] [ADR-0208]
// A save is a proposal of the definitions: where the caller may not approve it (no solo approval), nothing is stored and the answer is 202 with the proposal, its risk
// grade (a saved query is R1) and the approvals it needs; another person approves and merges it as any proposal, and then the query is in the main line.
func TestQcASaveWaitsInReviewForAnotherPerson(t *testing.T) {
	e, f := qcNew(t, false)
	st, out := e.call("both", "POST", qcSaved, qcSaved, qrDef)
	d := dfcData(out)
	if st != 202 || d["state"] != "in_review" || d["risk_grade"] != "R1" || d["saved_query"] != nil || d["set_no"] != nil || dfcStr(d, "proposal_id") == "" {
		t.Fatalf("a save with no solo approval: %d %v", st, out)
	}
	if need := d["approvals_needed"].(map[string]any); need["count"] != 1.0 || d["approvals_given"] != 0.0 {
		t.Fatalf("the approvals: %v", d)
	} else if roles, _ := need["roles"].([]any); len(roles) == 0 {
		t.Fatalf("the approvals name no role that may give them: %v", d)
	}
	if len(qcHead(t, e)) != 0 || len(f.saved) != 0 {
		t.Fatalf("nothing is stored before the merge: %v %v", qcHead(t, e), f.saved)
	}
	pid := dfcStr(d, "proposal_id")
	st, out = e.call("ap1", "GET", "/v1/proposals/"+pid, "/v1/proposals/{proposal_id}", "")
	if p := dfcData(out); st != 200 || p["state"] != "in_review" {
		t.Fatalf("the proposal: %d %v", st, out)
	}
	hash := dfcStr(dfcData(out), "content_hash")
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+pid+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`); st != 200 {
		t.Fatalf("the approval of another person: %d %v", st, out)
	}
	if st, out = e.call("ap1", "POST", "/v1/proposals/"+pid+":merge", dfcAction+"merge", `{}`); st != 200 {
		t.Fatalf("the merge: %d %v", st, out)
	}
	if ids := qcHead(t, e); len(ids) != 1 || ids[0] != "sq.servers-in-rack" {
		t.Fatalf("the item is in the main line: %v", ids)
	}
	if kinds := auditEvents(e.logs.String()); !strings.Contains(kinds, "saved_query_saved") {
		t.Errorf("the audit: %s", kinds)
	}
}

// auditEvents lists the events of the audit lines of a log.
func auditEvents(logs string) string {
	var events []string
	for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true {
			events = append(events, m["event"].(string))
		}
	}
	return strings.Join(events, " ")
}

// [REQ-592] [REQ-236] [ADR-0208]
// A caller who may not approve (an editor only) waits in review even where the policy lets a person approve their own change.
func TestQcAnEditorWhoMayNotApproveWaitsEvenWithSoloApproval(t *testing.T) {
	e, f := qcNew(t, true)
	st, out := e.call("ed1", "POST", qcSaved, qcSaved, qrDef)
	if d := dfcData(out); st != 202 || d["state"] != "in_review" || len(f.saved) != 0 {
		t.Fatalf("an editor who does not approve waits: %d %v", st, out)
	}
}

// [REQ-592] [REQ-236] [ADR-0208]
// Where the policy lets the caller approve their own change (solo approval) and the caller holds the approver role, the proposal is approved and merged in the call:
// 201 for a new query, 200 for a new revision, 200 for a removal (risk R2), and the table follows the merge.
func TestQcSoloApproverMergesNewRevisionAndRemoval(t *testing.T) {
	e, f := qcNew(t, true)
	st, out := e.call("both", "POST", qcSaved, qcSaved, qrDef)
	d := dfcData(out)
	if st != 201 || d["state"] != "merged" || d["risk_grade"] != "R1" || d["set_no"] != 1.0 || dfcStr(d, "proposal_id") == "" {
		t.Fatalf("a merged save: %d %v", st, out)
	}
	if sq, _ := d["saved_query"].(map[string]any); sq["id"] != "servers-in-rack" || sq["revision"] != 1.0 {
		t.Fatalf("the query after the merge: %v", d["saved_query"])
	}
	if f.follows != 1 || len(f.saved) != 1 {
		t.Fatalf("the table followed the merge: %d %v", f.follows, f.saved)
	}
	next := strings.Replace(qrDef, "Takes the name", "Gives the serial for the name", 1)
	e.ifMatch = `"r1"`
	st, out = e.call("both", "PUT", qcTarget, qcByID, next)
	if d = dfcData(out); st != 200 || d["state"] != "merged" || d["saved_query"].(map[string]any)["revision"] != 2.0 {
		t.Fatalf("a new revision: %d %v", st, out)
	}
	e.ifMatch = `"r2"`
	st, out = e.call("both", "PUT", qcTarget, qcByID, next)
	if d = dfcData(out); st != 200 || d["state"] != "unchanged" || d["proposal_id"] != nil {
		t.Fatalf("a definition the main line holds makes no proposal: %d %v", st, out)
	}
	st, out = e.call("both", "DELETE", qcTarget, qcByID, "")
	if d = dfcData(out); st != 200 || d["state"] != "merged" || d["risk_grade"] != "R2" || d["saved_query"] != nil {
		t.Fatalf("a removal: %d %v", st, out)
	}
	if ids := qcHead(t, e); len(ids) != 0 || len(f.saved) != 0 {
		t.Fatalf("the query is gone: %v %v", ids, f.saved)
	}
	if got := auditEvents(e.logs.String()); strings.Count(got, "saved_query_saved") != 2 || strings.Count(got, "definition_merged") != 3 || !strings.Contains(got, "saved_query_deleted") {
		t.Errorf("the audit lines: %s", got)
	}
}

// [REQ-592] [ADR-0208]
// A definition that is wrong is refused with its problems as before and no proposal is made; a service whose queries are not items of a store saves them in
// its table as it did.
func TestQcAWrongDefinitionMakesNoProposalAndATableOnlyServiceSavesThere(t *testing.T) {
	e, f := qcNew(t, true)
	st, out := e.call("both", "POST", qcSaved, qcSaved, `{"id":"bad","title":"t","description":"d","sql":"SELECT * FROM machine"}`)
	if st != 422 || !strings.Contains(out["code"].(string), "invalid_input") {
		t.Fatalf("a wrong definition: %d %v", st, out)
	}
	if props, _ := e.svc.Proposals(context.Background()); len(props) != 0 {
		t.Fatalf("a proposal was made: %v", props)
	}
	f.proposing = false
	st, out = e.call("both", "POST", qcSaved, qcSaved, qrDef)
	if sq, _ := dfcData(out)["saved_query"].(map[string]any); st != 201 || sq["id"] != "servers-in-rack" {
		t.Fatalf("a service whose queries are in its table alone: %d %v", st, out)
	}
}
