package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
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
	"github.com/ysk6506/praxium/backend/internal/proposalcheck"
)

// The decision of a person about a candidate is a proposal of the kind identity_exceptions (ADR-0242 decisions 3 and 5, ADR-0245). Every name these tests add starts with dpx.

// dpxKinds is the one kind these tests write: the real parse and check of the document, with the item named for the type.
type dpxKinds struct{}

var dpxInfo = httpapi.DefinitionKindInfo{Name: definitions.KindIdentityExceptions, Prefix: duplicates.ItemPrefix, Collection: "/v1/identity-exceptions"}

func (dpxKinds) Kinds() []httpapi.DefinitionKindInfo   { return []httpapi.DefinitionKindInfo{dpxInfo} }
func (dpxKinds) Catalogs() []httpapi.DefinitionCatalog { return nil }
func (dpxKinds) Plan(_ context.Context, kind, name string, body json.RawMessage, remove bool) (httpapi.DefinitionPlan, error) {
	if remove {
		return httpapi.DefinitionPlan{Name: name, Changes: []definitions.Change{{ItemID: dpxInfo.Prefix + name, Kind: kind, Name: name, Remove: true}}}, nil
	}
	doc, problems := duplicates.ParseExceptions(body)
	if len(problems) > 0 {
		var out []httpapi.DocProblem
		for _, p := range problems {
			out = append(out, httpapi.DocProblem{Pointer: p.Pointer, Code: p.Code, Params: p.Params, Message: p.Message})
		}
		return httpapi.DefinitionPlan{Name: name, Problems: out}, nil
	}
	norm, err := definitions.NormalizeBody(body)
	if err != nil {
		return httpapi.DefinitionPlan{}, err
	}
	return httpapi.DefinitionPlan{Name: doc.Type, Title: "decisions about " + doc.Type, Changes: []definitions.Change{{ItemID: dpxInfo.Prefix + doc.Type, Kind: kind, Name: doc.Type, SchemaVersion: 1, Body: norm}}}, nil
}

func dpxWorld(t *testing.T, grants access.GrantStore, roles ...access.Role) (*duplicateWorld, *definitions.Service) {
	t.Helper()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	ch := &httpapi.DefinitionChanges{Svc: svc, Assess: func(_ context.Context, entries []definitions.BranchEntry) (proposalcheck.Risk, error) {
		return proposalcheck.Assess(proposalcheck.Input{Entries: entries}), nil
	}}
	w := newDuplicateWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}, changes: httpapi.StaticChanges(ch), kinds: dpxKinds{}, grants: grants}, roles...)
	return w, svc
}

// [REQ-1703]
// A decision about a candidate becomes a proposal with the row in the item of the type: the pair, the verdict, the reason and the keys; the answer says what the merge would do,
// and the audit line has the length of the reason and no text of it.
func TestADecisionAboutACandidateIsAProposalOfTheExceptionsOfItsType(t *testing.T) {
	w, svc := dpxWorld(t, nil, access.RoleEditor)
	const reason = "one chassis seen by two sources"
	r := w.post("/v1/kgs/main/duplicate-candidates/"+w.two+":propose", `{"verdict":"same","reason":"`+reason+`"}`)
	if r.status != http.StatusAccepted {
		t.Fatalf("propose: %d %s", r.status, r.body)
	}
	if err := contractValidator(t).ValidateResponse(http.MethodPost, "/v1/kgs/{kg}/duplicate-candidates/{candidate_id}:propose", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatalf("%v\n%s", err, r.body)
	}
	data := r.json(t)["data"].(map[string]any)
	if data["verdict"] != "same" || data["candidate_id"] != w.two || data["merge_preview"] == nil || data["dry_run"] == nil {
		t.Fatalf("the answer: %+v", data)
	}
	if loc := r.header.Get("Location"); !strings.HasPrefix(loc, "/v1/proposals/") {
		t.Fatalf("Location: %q", loc)
	}
	branches, err := svc.Branches(context.Background())
	if err != nil || len(branches) != 1 {
		t.Fatalf("the proposal makes a branch: %v %v", branches, err)
	}
	entries, err := svc.Draft(context.Background(), branches[0].ID)
	if err != nil || len(entries) != 1 || entries[0].Kind != definitions.KindIdentityExceptions || entries[0].ItemID != "ix.PhysicalServer" {
		t.Fatalf("the item of the proposal: %+v %v", entries, err)
	}
	doc, problems := duplicates.ParseExceptions(entries[0].Body)
	if len(problems) > 0 || len(doc.Rows) != 1 || doc.Rows[0].Verdict != duplicates.VerdictSame || doc.Rows[0].Reason != reason || doc.Rows[0].EvidenceRef != w.two {
		t.Fatalf("the row: %+v %v", doc, problems)
	}
	logs := w.logs.String()
	if !strings.Contains(logs, `"duplicate_decision_proposed"`) || !strings.Contains(logs, `"reason_length":31`) || strings.Contains(logs, reason) {
		t.Fatalf("the audit line of the proposal:\n%s", logs)
	}
}

// [REQ-1703]
// A decision needs a reason and a known verdict; a caller who only reads cannot decide; a pair with an object the caller cannot read is not found.
func TestADecisionNeedsAReasonAndAnEditorWhoReadsBothObjects(t *testing.T) {
	w, _ := dpxWorld(t, nil, access.RoleEditor)
	for body, code := range map[string]string{`{"verdict":"same"}`: "invalid_input.field", `{"verdict":"maybe","reason":"x"}`: "invalid_input.field", `{"verdict":"different","survivor":"x","reason":"x"}`: "invalid_input.field"} {
		if r := w.post("/v1/kgs/main/duplicate-candidates/"+w.two+":propose", body); r.status != http.StatusUnprocessableEntity || r.json(t)["code"] != code {
			t.Fatalf("%s: %d %s", body, r.status, r.body)
		}
	}
	if r := w.post("/v1/kgs/main/duplicate-candidates/dc-nothing:propose", `{"verdict":"same","reason":"x"}`); r.status != http.StatusNotFound {
		t.Fatalf("a candidate that is not there: %d %s", r.status, r.body)
	}
	if r := w.post("/v1/kgs/main/duplicate-candidates/"+w.mixed+":propose", `{"verdict":"different","reason":"x"}`); r.status != http.StatusAccepted {
		t.Fatalf("an editor who reads both: %d %s", r.status, r.body)
	}
	viewer, _ := dpxWorld(t, nil, access.RoleViewer)
	if r := viewer.post("/v1/kgs/main/duplicate-candidates/"+viewer.two+":propose", `{"verdict":"same","reason":"x"}`); r.status != http.StatusForbidden {
		t.Fatalf("a viewer: %d %s", r.status, r.body)
	}
	one, _ := dpxWorld(t, dpxServersOnlyAsEditor(), access.RoleEditor)
	if r := one.post("/v1/kgs/main/duplicate-candidates/"+one.mixed+":propose", `{"verdict":"same","reason":"x"}`); r.status != http.StatusNotFound {
		t.Fatalf("a caller who reads one object of the pair: %d %s", r.status, r.body)
	}
}

// dpxServersOnlyAsEditor is the grants of an editor who edits the servers and reads nothing else.
func dpxServersOnlyAsEditor() access.GrantStore {
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleEditor, MaxGrade: access.GradeOpen,
		Scope: access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "PhysicalServer"}}}, GrantedBy: "root", GrantedAt: at})
	return store
}

// dpxBook is the candidates of the memory store with the history of identity of the store of the world and the keys of its objects, as the server's desk gives them.
type dpxBook struct {
	*duplicates.MemStore
	world *kgWorld
}

func (b *dpxBook) IdentityEvents(ctx context.Context, kg graph.KGID) ([]graph.IdentityEvent, error) {
	snap, err := b.world.store.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		return nil, err
	}
	return snap.IdentityEvents(ctx)
}

// [REQ-1705]
// The history of identity lists a merge to a caller who reads both of its objects; "revert this merge" is a proposal that turns the pair into different, and an event that is
// not a merge or is not there is refused.
func TestTheHistoryOfIdentityListsAMergeAndRevertingItIsAProposalOfDifferent(t *testing.T) {
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	svc, err := definitions.New(definitions.Config{Store: definitions.NewMemoryStore(), Clock: clock, IDs: kernel.NewSequentialIDs()})
	if err != nil {
		t.Fatal(err)
	}
	ch := &httpapi.DefinitionChanges{Svc: svc}
	book := &dpxBook{MemStore: duplicates.NewMemStore()}
	w := buildKGWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}, changes: httpapi.StaticChanges(ch), kinds: dpxKinds{},
		duplicates: func(graph.KG) kgread.DuplicateBook { return book }}, access.RoleEditor)
	book.world = w
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	applier, err := graph.NewApplier(w.store, fx.Reg, graph.NewTestKeyProvider("h"), clock, kernel.NewSequentialIDs(), graph.Options{Semantic: 1})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := applier.Acquire(ctx, w.kg.ID)
	if err != nil {
		t.Fatal(err)
	}
	gone, kept := fx.ServerID("SN-DUP-1"), fx.ServerID("SN-DUP-2")
	if _, err := applier.Apply(ctx, w.kg.ID, lease, graph.Batch{Objects: []graph.ObjectUpsert{fx.Server("SN-DUP-1", "M1"), fx.Server("SN-DUP-2", "M1")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := applier.Apply(ctx, w.kg.ID, lease, graph.Batch{RetireObjects: []graph.ObjectID{gone}, Events: []graph.IdentityEvent{{Kind: graph.EventMerge, Retired: gone, Into: kept}}}); err != nil {
		t.Fatal(err)
	}
	r := w.get("/v1/kgs/main/identity-events")
	if r.status != http.StatusOK {
		t.Fatalf("list: %d %s", r.status, r.body)
	}
	if err := contractValidator(t).ValidateResponse(http.MethodGet, "/v1/kgs/{kg}/identity-events", r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		t.Fatalf("%v\n%s", err, r.body)
	}
	items := r.json(t)["data"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["kind"] != "merge" {
		t.Fatalf("the events: %s", r.body)
	}
	id := items[0].(map[string]any)["event_id"].(string)
	if bad := w.get("/v1/kgs/main/identity-events?sort=change_seq"); bad.status != http.StatusBadRequest {
		t.Fatalf("only the newest first is given: %d %s", bad.status, bad.body)
	}
	if newest := w.get("/v1/kgs/main/identity-events?sort=-change_seq&fields=event_id,kind"); newest.status != http.StatusOK ||
		len(newest.json(t)["data"].([]any)[0].(map[string]any)) != 2 {
		t.Fatalf("the fields of the items: %d %s", newest.status, newest.body)
	}
	if one := w.get("/v1/kgs/main/identity-events/" + id); one.status != http.StatusOK {
		t.Fatalf("one: %d %s", one.status, one.body)
	}
	if none := w.get("/v1/kgs/main/identity-events/ie-999-0"); none.status != http.StatusNotFound {
		t.Fatalf("an event that is not there: %d %s", none.status, none.body)
	}
	if bad := w.post("/v1/kgs/main/identity-events/"+id+":revert", `{}`); bad.status != http.StatusUnprocessableEntity {
		t.Fatalf("a revert with no reason: %d %s", bad.status, bad.body)
	}
	rev := w.post("/v1/kgs/main/identity-events/"+id+":revert", `{"reason":"two chassis after all"}`)
	if rev.status != http.StatusAccepted {
		t.Fatalf("revert: %d %s", rev.status, rev.body)
	}
	branches, err := svc.Branches(ctx)
	if err != nil || len(branches) != 1 {
		t.Fatalf("the revert makes a proposal: %v %v", branches, err)
	}
	entries, err := svc.Draft(ctx, branches[0].ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the item: %+v %v", entries, err)
	}
	doc, problems := duplicates.ParseExceptions(entries[0].Body)
	if len(problems) > 0 || len(doc.Rows) != 1 || doc.Rows[0].Verdict != duplicates.VerdictDifferent || doc.Rows[0].Reason != "two chassis after all" {
		t.Fatalf("the row: %+v %v", doc, problems)
	}
}
