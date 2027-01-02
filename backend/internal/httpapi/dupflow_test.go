package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The whole way of a duplicate over HTTP, as a person walks it (ADR-0242, ADR-0252): the candidate, the decision "same", its approval by another person through the
// route of the proposals, the merge of the definitions, the computation that takes the decision, the read by the old id, the revert of the merge as a proposal, its
// approval and the split. The computation is the one of the runs of the ingestion, which the tests of the server walk on PostgreSQL (ADR-0266); the store here has none,
// so the test writes to it what that computation writes. Every name these tests add starts with dfw.

// dfwDecisions gives the computation the rows of the exceptions at the head of the definitions, as the server does.
type dfwDecisions struct {
	svc *definitions.Service
	reg *model.Registry
}

func (d dfwDecisions) Rows(ctx context.Context) ([]duplicates.Decision, error) {
	head, ok, err := d.svc.Head(ctx)
	if err != nil || !ok {
		return nil, err
	}
	items, err := d.svc.SetItems(ctx, head.No)
	if err != nil {
		return nil, err
	}
	var out []duplicates.Decision
	for _, it := range items {
		if it.Kind != definitions.KindIdentityExceptions {
			continue
		}
		doc, problems := duplicates.ParseExceptions(it.Body)
		ot, found := d.reg.ObjectTypeByName(doc.Type)
		if len(problems) > 0 || !found {
			continue
		}
		for _, row := range doc.Rows {
			out = append(out, duplicates.Decision{TypeID: ot.ID.String(), TypeName: ot.Name, Set: int(head.No), Row: row})
		}
	}
	return out, nil
}

type dfwFlow struct {
	t      *testing.T
	w      *kgWorld
	rows   dfwDecisions
	writer *graph.Applier
	// upserts make each object of the pair again, as its records do after a split
	upserts map[string]graph.ObjectUpsert
	cand    string
	pair    [2]string
	keys    int
}

// dfwNew is a server with a candidate for duplicates, the definitions over a memory store, two accounts (an editor and an approver) and the computation that takes the
// decisions of the head.
func dfwNew(t *testing.T) *dfwFlow { return dfwNewWith(t, nil, nil) }

// dfwNewWith is dfwNew with the grants of the server and more accounts.
func dfwNewWith(t *testing.T, grants access.GrantStore, more dfcAuthn) *dfwFlow {
	t.Helper()
	fx, err := graph.NewFixture()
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
	server, _ := fx.Reg.ObjectTypeByName("PhysicalServer")
	a, b := fx.ServerID("SN-000000"), fx.ServerID("SN-000001")
	upserts := map[string]graph.ObjectUpsert{a.String(): fx.Server("SN-000000", ""), b.String(): fx.Server("SN-000001", "")}
	if a.String() > b.String() {
		a, b = b, a
	}
	cand := duplicates.Candidate{ID: duplicates.CandidateID(server.ID.String(), a, b), Type: server.ID.String(), A: a, B: b, Verdict: model.VerdictPossiblySame, Score: 0.9,
		Evidence: []duplicates.Evidence{{Name: "management_address", ValueHash: "h1"}}, Sources: []string{"src-inventory"}, State: duplicates.StateOpen, FirstSeq: 1, LastSeq: 2}
	book := &dpxBook{MemStore: duplicates.NewMemStore()}
	person := func(roles ...access.Role) dfcWho { return dfcWho{access.SubjectPerson, roles} }
	f := &dfwFlow{t: t, cand: cand.ID, pair: [2]string{a.String(), b.String()}}
	f.w = buildKGWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}, changes: httpapi.StaticChanges(ch), kinds: dpxKinds{},
		grants: grants, authn: dfwAccounts(more, person),
		duplicates: func(kg graph.KG) kgread.DuplicateBook {
			if err := book.Upsert(context.Background(), kg.ID, cand); err != nil {
				t.Fatal(err)
			}
			return book
		}}, access.RoleViewer)
	book.world = f.w
	writer, err := graph.NewApplier(f.w.store, fx.Reg, graph.NewTestKeyProvider("dfw"), clock, kernel.NewSequentialIDs(), graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	f.rows, f.writer, f.upserts = dfwDecisions{svc, fx.Reg}, writer, upserts
	return f
}

func dfwAccounts(more dfcAuthn, person func(...access.Role) dfcWho) dfcAuthn {
	out := dfcAuthn{"ed1": person(access.RoleEditor), "ap1": person(access.RoleApprover)}
	for k, v := range more {
		out[k] = v
	}
	return out
}

// call sends a request as an account and checks the answer against the contract when the template is given.
func (f *dfwFlow) call(who, method, target, template, body string) (int, map[string]any) {
	f.t.Helper()
	f.keys++
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+who)
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Idempotency-Key", fmt.Sprintf("dfw-key-%04d", f.keys))
	}
	rec := httptest.NewRecorder()
	f.w.handler.ServeHTTP(rec, req)
	flat := map[string]string{}
	for k, v := range rec.Header() {
		flat[strings.ToLower(k)] = v[0]
	}
	r := reply{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes(), headers: flat}
	if template != "" {
		if err := contractValidator(f.t).ValidateResponse(method, template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
			f.t.Errorf("%s %s: %v: %s", method, template, err, r.body)
		}
	}
	return rec.Code, r.json(f.t)
}

// walk approves a proposal as the approver and merges it as the editor, and computes the KG under the rows.
func (f *dfwFlow) walk(proposal string) {
	f.t.Helper()
	st, out := f.call("ap1", "GET", "/v1/proposals/"+proposal, "/v1/proposals/{proposal_id}", "")
	hash := dfcStr(dfcData(out), "content_hash")
	if st != 200 || hash == "" {
		f.t.Fatalf("read the proposal: %d %v", st, out)
	}
	st, out = f.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", dfcAction+"approve", `{"content_hash":"`+hash+`"}`)
	if st != 200 || dfcStr(dfcData(out), "state") != "approved" {
		f.t.Fatalf("the approval of the decision about a duplicate: %d %v", st, out)
	}
	if st, out = f.call("ed1", "POST", "/v1/proposals/"+proposal+":merge", dfcAction+"merge", `{}`); st != 200 {
		f.t.Fatalf("merge: %d %v", st, out)
	}
	f.compute()
}

// compute writes to the KG what its computation makes of the rows: the object of a pair decided to be one that goes is retired and the history says into which, and a
// pair decided to be two whose object had gone has it back, with a split in the history.
func (f *dfwFlow) compute() {
	t, ctx := f.t, context.Background()
	t.Helper()
	rows, err := f.rows.Rows(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("the rows of the decisions: %+v %v", rows, err)
	}
	row := rows[0].Row
	stays, goes := row.Pair[0], row.Pair[1]
	if row.Survivor == goes {
		stays, goes = goes, stays
	}
	into, _ := kernel.ParseID[graph.ObjectKind](stays)
	retired, _ := kernel.ParseID[graph.ObjectKind](goes)
	var batch graph.Batch
	switch row.Verdict {
	case duplicates.VerdictSame:
		batch = graph.Batch{RetireObjects: []graph.ObjectID{retired}, RetireLinks: f.linksOf(retired),
			Events: []graph.IdentityEvent{{Kind: graph.EventMerge, Retired: retired, Into: into, Cause: graph.MergeCauseDecision}}}
	default:
		// the row of a revert names no survivor: the object that went is the one the history retired
		events, err := (&dpxBook{world: f.w}).IdentityEvents(ctx, f.w.kg.ID)
		if err != nil || len(events) == 0 {
			t.Fatalf("the history before the split: %v %v", events, err)
		}
		retired, into = events[len(events)-1].Retired, events[len(events)-1].Into
		batch = graph.Batch{Objects: []graph.ObjectUpsert{f.upserts[retired.String()]}, Events: []graph.IdentityEvent{{Kind: graph.EventSplit, Retired: retired, Into: into}}}
	}
	lease, err := f.writer.Acquire(ctx, f.w.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.writer.Apply(ctx, f.w.kg.ID, lease, batch); err != nil {
		t.Fatal(err)
	}
	if err := f.writer.Release(ctx, lease); err != nil {
		t.Fatal(err)
	}
}

// linksOf are the links at an object, which go when it is retired (the world of these tests does not read them).
func (f *dfwFlow) linksOf(id graph.ObjectID) []graph.LinkID {
	f.t.Helper()
	snap, err := f.w.store.Snapshot(context.Background(), graph.ReadPoint{KG: f.w.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		f.t.Fatal(err)
	}
	links, err := snap.LinksOf(context.Background(), id, graph.Both)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []graph.LinkID
	for _, l := range links {
		out = append(out, l.ID)
	}
	return out
}

// objects reads both ids of the pair and tells which of them the answer is for.
func (f *dfwFlow) objects() (ids [2]string, resolved [2]string) {
	f.t.Helper()
	for i, id := range f.pair {
		st, out := f.call("ed1", "GET", "/v1/kgs/main/objects/"+id, "", "")
		if st != 200 {
			f.t.Fatalf("read %s: %d %v", id, st, out)
		}
		d := dfcData(out)
		obj, _ := d["object"].(map[string]any)
		ids[i], resolved[i] = dfcStr(obj, "object_id"), dfcStr(d, "resolved_from")
	}
	return ids, resolved
}

// [REQ-1840] The decision "same" about a candidate is approved through the route of the proposals by a person who reads both objects (it was refused as an object that
// is not there), merged, applied, read by the old id, and the revert of the merge walks the same way back to two objects.
func TestDfwADuplicateIsMergedAndSplitByHTTPAlone(t *testing.T) {
	f := dfwNew(t)
	st, out := f.call("ed1", "POST", "/v1/kgs/main/duplicate-candidates/"+f.cand+":propose", "/v1/kgs/{kg}/duplicate-candidates/{candidate_id}:propose", `{"verdict":"same","reason":"one chassis seen by two sources"}`)
	if st != http.StatusAccepted {
		t.Fatalf("propose: %d %v", st, out)
	}
	f.walk(dfcStr(dfcData(out), "proposal_id"))

	ids, resolved := f.objects()
	if ids[0] != ids[1] || (resolved[0] == "") == (resolved[1] == "") {
		t.Fatalf("the old id of the merged object answers with the survivor and says so: %v %v", ids, resolved)
	}
	st, out = f.call("ed1", "GET", "/v1/kgs/main/identity-events", "/v1/kgs/{kg}/identity-events", "")
	events, _ := out["data"].([]any)
	if st != 200 || len(events) != 1 || events[0].(map[string]any)["kind"] != "merge" {
		t.Fatalf("the history of identity has the merge: %d %v", st, out)
	}
	event := events[0].(map[string]any)["event_id"].(string)

	st, out = f.call("ed1", "POST", "/v1/kgs/main/identity-events/"+event+":revert", "", `{"reason":"two chassis after all"}`)
	if st != http.StatusAccepted {
		t.Fatalf("revert: %d %v", st, out)
	}
	f.walk(dfcStr(dfcData(out), "proposal_id"))

	ids, resolved = f.objects()
	if ids[0] == ids[1] || resolved[0] != "" || resolved[1] != "" {
		t.Fatalf("after the split the two ids are two objects: %v %v", ids, resolved)
	}
	st, out = f.call("ed1", "GET", "/v1/kgs/main/identity-events?sort=-change_seq", "", "")
	events, _ = out["data"].([]any)
	if st != 200 || len(events) < 2 || events[0].(map[string]any)["kind"] != "split" {
		t.Fatalf("the history of identity has the split: %d %v", st, out)
	}
}
