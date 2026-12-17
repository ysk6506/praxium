package httpapi_test

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The events of ADR-0224 (REQ-1313 to REQ-1318): what a screen keeps itself up to date by, each told to the caller that may be told by the judgement every read
// makes. Every name here starts with evm. The log is fed by the test, as the composition root feeds it, and what is read goes through the route.

type evmWorld struct {
	*kgWorld
	log *events.Log
}

// evmNew is a server of a KG with the health and the metrics of obsWorld, whose only caller (test-user) has the grants scope gives (none: the role alone).
func evmNew(t *testing.T, scope *access.Scope) *evmWorld {
	t.Helper()
	at := time.Date(2030, 1, 2, 2, 0, 0, 0, time.UTC)
	store := &grStore{clock: kernel.NewManualClock(at.Add(time.Hour))}
	if scope != nil {
		store.grants = append(store.grants, access.Grant{ID: "g-1", SubjectID: "test-user", SubjectKind: access.SubjectPerson, Role: access.RoleViewer, MaxGrade: access.GradeOpen,
			Scope: *scope, GrantedBy: "root", GrantedAt: at})
	}
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(at.Add(time.Hour)), Bytes: kernel.NewSeededBytes(4)})
	if err != nil {
		t.Fatal(err)
	}
	opts := kgOptions{grants: store, scopeKeys: true, rackLabels: true, events: log}
	return &evmWorld{kgWorld: obsWorldWith(t, opts, false), log: log}
}

func (w *evmWorld) add(kind string, res events.Resource, kg string, data map[string]any) {
	w.t.Helper()
	if _, err := w.log.Append(kind, res, kg, data); err != nil {
		w.t.Fatalf("%s: %v", kind, err)
	}
}

// told is the events of a kind the caller reads, as the route gives them.
func (w *evmWorld) told(kind string) []map[string]any {
	w.t.Helper()
	r := w.get("/v1/events?kinds=" + kind)
	if r.status != 200 {
		w.t.Fatalf("%s: %d %s", kind, r.status, r.body)
	}
	var out []map[string]any
	for _, x := range r.json(w.t)["data"].([]any) {
		out = append(out, x.(map[string]any))
	}
	return out
}

func (w *evmWorld) runEvents() {
	run := events.Resource{Type: "sync-runs", ID: "7"}
	w.add(events.KindRunStarted, run, "main", map[string]any{"run_id": "R-000007", "source_id": "src_racks", "kg": "main", "trigger": "manual"})
	w.add(events.KindRunStage, run, "main", map[string]any{"run_id": "R-000007", "source_id": "src_racks", "kg": "main", "from": "receiving", "to": "computing"})
	w.add(events.KindRunProgress, run, "main", map[string]any{"run_id": "R-000007", "source_id": "src_racks", "kg": "main", "stage": "receiving", "unit": "rows", "done": 40, "total": 100})
	w.add(events.KindVersionSealed, events.Resource{Type: "kgs", ID: "main"}, "main", map[string]any{"version_id": "ver_1", "version_no": 3, "seal_kind": "sync", "generation": 1})
}

// [REQ-1313] [REQ-1314]
// The start and the stage of a run go to whoever reads the KG; the rows a run has taken and the sealing of a version go only to a caller that reads every
// object of the KG: a caller of one label of the racks (a row condition) is told neither, as a number of rows or "a version was sealed" says what it may not read.
func TestEvmRunAndVersionEventsGoToTheCallersThatMayBeTold(t *testing.T) {
	w := evmNew(t, nil)
	w.runEvents()
	for kind, want := range map[string]int{events.KindRunStarted: 1, events.KindRunStage: 1, events.KindRunProgress: 1, events.KindVersionSealed: 1} {
		if got := w.told(kind); len(got) != want {
			t.Errorf("a caller of the whole KG is told %d of %s, want %d", len(got), kind, want)
		}
	}
	got := w.told(events.KindRunProgress)[0]["data"].(map[string]any)
	if got["done"].(float64) != 40 || got["total"].(float64) != 100 {
		t.Errorf("the progress as told: %v", got)
	}
	w = evmNew(t, &access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}})
	w.runEvents()
	for kind, want := range map[string]int{events.KindRunStarted: 1, events.KindRunStage: 1, events.KindRunProgress: 0, events.KindVersionSealed: 0} {
		if got := w.told(kind); len(got) != want {
			t.Errorf("a caller of the label alpha is told %d of %s, want %d", len(got), kind, want)
		}
	}
	w = evmNew(t, &access.Scope{KGs: []string{"other"}})
	w.runEvents()
	for _, kind := range []string{events.KindRunStarted, events.KindRunStage, events.KindRunProgress, events.KindVersionSealed} {
		if got := w.told(kind); len(got) != 0 {
			t.Errorf("a caller with no grant in the KG is told %s: %v", kind, got)
		}
	}
}

func (w *evmWorld) definitionEvents() {
	w.add(events.KindProposalState, events.Resource{Type: "proposals", ID: "prop_1"}, "", map[string]any{"proposal_id": "prop_1", "branch_id": "br_1", "from": "draft", "to": "in_review", "approvals": 0})
	w.add(events.KindDefinitionMerged, events.Resource{Type: "definition-sets", ID: "4"}, "", map[string]any{"set_no": 4, "origin": "change", "proposal_id": "prop_1"})
}

// [REQ-1315]
// The proposals and the sets are not of a KG: they go to a caller whose grants name no source, type or mapping to narrow what it reads of the definitions, and
// not to one whose grant names a member.
func TestEvmDefinitionEventsGoToTheCallersThatReadTheDefinitionsWhole(t *testing.T) {
	w := evmNew(t, nil)
	w.definitionEvents()
	for _, kind := range []string{events.KindProposalState, events.KindDefinitionMerged} {
		if got := w.told(kind); len(got) != 1 {
			t.Errorf("a caller of the whole is told %d of %s, want 1", len(got), kind)
		}
	}
	w = evmNew(t, &access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Site"}}})
	w.definitionEvents()
	for _, kind := range []string{events.KindProposalState, events.KindDefinitionMerged} {
		if got := w.told(kind); len(got) != 0 {
			t.Errorf("a caller of the sites is told %s: %v", kind, got)
		}
	}
}

// [REQ-1316]
// The health of a resource that changed is told to a caller that sees the resource, as the health route shows it: a caller of the sites only does not see a
// source or the type Rack, so it is told nothing of them, and the log is read the same for it as when nothing changed.
func TestEvmHealthChangedGoesToTheCallersThatSeeTheResource(t *testing.T) {
	changed := func(w *evmWorld) {
		w.add(events.KindHealthChanged, events.Resource{Type: "kgs", ID: "main"}, "main", map[string]any{"resource_kind": observe.ResSource, "resource_id": "src_servers", "from": "healthy", "to": "failing"})
		w.add(events.KindHealthChanged, events.Resource{Type: "kgs", ID: "main"}, "main", map[string]any{"resource_kind": observe.ResObjectType, "resource_id": "Rack", "to": "degraded"})
	}
	w := evmNew(t, nil)
	changed(w)
	if got := w.told(events.KindHealthChanged); len(got) != 2 {
		t.Fatalf("a caller of the whole KG is told %d, want 2", len(got))
	}
	w = evmNew(t, &access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Site"}}})
	changed(w)
	if got := w.told(events.KindHealthChanged); len(got) != 0 {
		t.Errorf("a caller of the sites is told of resources it does not see: %v", got)
	}
	w = evmNew(t, &access.Scope{KGs: []string{"other"}})
	changed(w)
	if got := w.told(events.KindHealthChanged); len(got) != 0 {
		t.Errorf("a caller with no grant in the KG is told: %v", got)
	}
}

// [REQ-1317]
// The metrics that moved are told as the series the caller reads the points of: a caller of the sites is told none of the two series (so the event is not sent),
// and a caller of the whole KG is told both.
func TestEvmMetricsChangedIsCutToTheSeriesTheCallerSees(t *testing.T) {
	series := []events.MetricRef{
		{Metric: observe.MAttributeFill, ResourceKind: observe.ResAttribute, ResourceID: "Rack.name"},
		{Metric: observe.MRecordsReceived, ResourceKind: observe.ResDataset, ResourceID: "src_servers/ds_servers"},
	}
	moved := func(w *evmWorld) {
		w.add(events.KindMetricsChanged, events.Resource{Type: "kgs", ID: "main"}, "main", map[string]any{"series": series, "truncated": false})
	}
	w := evmNew(t, nil)
	moved(w)
	got := w.told(events.KindMetricsChanged)
	if len(got) != 1 || len(got[0]["data"].(map[string]any)["series"].([]any)) != 2 {
		t.Fatalf("a caller of the whole KG is told %v", got)
	}
	w = evmNew(t, &access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Site"}}})
	moved(w)
	if got := w.told(events.KindMetricsChanged); len(got) != 0 {
		t.Errorf("a caller of the sites is told series it does not read: %v", got)
	}
	w = evmNew(t, &access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}})
	moved(w)
	for _, e := range w.told(events.KindMetricsChanged) {
		for _, s := range e["data"].(map[string]any)["series"].([]any) {
			if s.(map[string]any)["resource_id"] == "Rack.name" {
				t.Errorf("a caller cut by rows is told the fill of an attribute of the racks: %v", e)
			}
		}
	}
}

// [REQ-1318]
// Every new kind is in the catalog of the event codes with its fields, and GET /v1/events says the same names.
func TestEvmTheCatalogListsTheNewKinds(t *testing.T) {
	w := evmNew(t, nil)
	r := w.get("/v1/catalog/event-codes?limit=200")
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	have := map[string]bool{}
	for _, x := range r.json(t)["data"].([]any) {
		have[x.(map[string]any)["code"].(string)] = true
	}
	for _, kind := range []string{events.KindRunStarted, events.KindRunStage, events.KindRunProgress, events.KindVersionSealed, events.KindProposalState,
		events.KindDefinitionMerged, events.KindHealthChanged, events.KindMetricsChanged} {
		if !have[kind] {
			t.Errorf("%s is not in the catalog", kind)
		}
	}
}

// [REQ-1315]
// A change that goes through the routes tells its proposal at each state it comes to and the set it makes, to a caller that reads the definitions whole; a
// caller that may not read the definitions is told nothing.
func TestEvmAChangeTellsItsProposalAndItsSet(t *testing.T) {
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), Bytes: kernel.NewSeededBytes(4)})
	if err != nil {
		t.Fatal(err)
	}
	dfcEvents = log
	defer func() { dfcEvents = nil }()
	e := dfcNew(t, false, nil)
	_, proposal, hash, _ := e.open("ed1", "first", dfcPut("note", "one"))
	e.review("ed1", proposal)
	e.call("ap1", "POST", "/v1/proposals/"+proposal+":approve", "", `{"content_hash":"`+hash+`"}`)
	if st, out := e.call("ed1", "POST", "/v1/proposals/"+proposal+":merge", "", `{}`); st != 200 {
		t.Fatalf("merge: %d %v", st, out)
	}
	_, out := e.call("viewer", "GET", "/v1/events?kinds=proposal_state_changed,definition_merged", "", "")
	var states []string
	sets := 0
	for _, x := range out["data"].([]any) {
		ev := x.(map[string]any)
		d := ev["data"].(map[string]any)
		switch ev["kind"] {
		case events.KindProposalState:
			if d["proposal_id"] != proposal {
				t.Errorf("another proposal: %v", d)
			}
			states = append(states, d["to"].(string))
		case events.KindDefinitionMerged:
			sets++
			if d["set_no"].(float64) != 1 || d["origin"] != "change" {
				t.Errorf("the set: %v", d)
			}
		}
	}
	want := []string{"draft", "in_review", "approved", "merged"}
	if len(states) < len(want) {
		t.Fatalf("the proposal told %v, want at least %v", states, want)
	}
	for i, w := range want {
		if states[len(states)-len(want)+i] != w {
			t.Errorf("the states told: %v, want the last to be %v", states, want)
			break
		}
	}
	if sets != 1 {
		t.Errorf("sets told %d times, want 1", sets)
	}
}

// [REQ-1315] [REQ-1320]
// A rejection through the route tells the proposal as closed, with the reason rejected.
func TestEvmARejectionTellsTheProposalAsClosedWithItsReason(t *testing.T) {
	log, err := events.NewLog(events.Config{Clock: kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)), Bytes: kernel.NewSeededBytes(4)})
	if err != nil {
		t.Fatal(err)
	}
	dfcEvents = log
	defer func() { dfcEvents = nil }()
	e := dfcNew(t, false, nil)
	_, proposal, hash, _ := e.open("ed1", "first", dfcPut("note", "one"))
	e.review("ed1", proposal)
	if st, out := e.call("ap1", "POST", "/v1/proposals/"+proposal+":reject", "", rejectBody(hash, "no owner")); st != 200 {
		t.Fatalf("reject: %d %v", st, out)
	}
	_, out := e.call("viewer", "GET", "/v1/events?kinds=proposal_state_changed", "", "")
	var last map[string]any
	for _, x := range out["data"].([]any) {
		last = x.(map[string]any)["data"].(map[string]any)
	}
	if last == nil || last["to"] != "closed" || last["from"] != "in_review" || last["close_reason"] != "rejected" || last["proposal_id"] != proposal {
		t.Errorf("the last event of the proposal: %v", last)
	}
}
