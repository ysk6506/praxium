package proposalcheck

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The candidate KG on synthetic records (ADR-0195): a source of servers and of VMs, a mapping of each, and the records a KG would keep for them.

const (
	cndSource = `{"id":"src_cnd","name":"cnd","adapter":"file","datasets":[
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]},
 {"id":"ds_vms","parser":"json_lines","natural_key":["uuid"],"columns":[{"name":"uuid"},{"name":"name"}]}]}`
	cndServerFeed = `{"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}`
	cndVMFeed = `{"id":"f_vm","dataset":"ds_vms","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],"identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}`
)

func cndPlan(t *testing.T, source string, feeds ...string) *ingest.Plan {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseSource(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(`{"feeds":[` + strings.Join(feeds, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := ingest.CompileScale(reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// cndRecords is a Records over fixed cells by "source/dataset"; it asks for as many as it is told to give.
type cndRecords map[string]ingest.StoredRecords

func (r cndRecords) StoredRecords(_ context.Context, source, dataset string, limit int) (ingest.StoredRecords, error) {
	rec := r[source+"/"+dataset]
	if len(rec.Keys) > limit {
		rec.Keys, rec.Cells, rec.Sampled = rec.Keys[:limit], rec.Cells[:limit], true
	}
	return rec, nil
}

func cndStored() cndRecords {
	return cndRecords{
		"src_cnd/ds_servers": {Keys: []string{"SV1", "SV2"}, Cells: [][]string{{"SV1", "sn1", "Zorvane"}, {"SV2", "sn2", "Zorvane"}}, Total: 2},
		"src_cnd/ds_vms":     {Keys: []string{"u-1", "u-2"}, Cells: [][]string{{"u-1", "vm one"}, {"u-2", "vm two"}}, Total: 2},
	}
}

func cndCompute(t *testing.T, base, next []*ingest.Plan, rec Records) Candidate {
	t.Helper()
	return ComputeCandidate(context.Background(), CandidateInput{Base: base, Next: next, Records: rec})
}

func cndDelta(c Candidate, typ string) TypeDelta {
	for _, d := range c.Objects {
		if d.Type == typ {
			return d
		}
	}
	return TypeDelta{}
}

// [REQ-219] A candidate that changes nothing the rows make shows no difference, whatever the plans say.
func TestCandidateOfAChangeThatMakesTheSameKeysShowsNoDifference(t *testing.T) {
	base := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed)}
	renamed := strings.Replace(cndServerFeed, `"attribute":"name","column":"asset_id"`, `"attribute":"name","column":"serial"`, 1)
	next := []*ingest.Plan{cndPlan(t, cndSource, renamed, cndVMFeed)}
	c := cndCompute(t, base, next, cndStored())
	if !c.Computed || c.Changed || c.ObjectsBase != 4 || c.ObjectsNext != 4 || c.Sampled || len(c.Incomplete) != 0 {
		t.Fatalf("want 4 objects either way and no difference: %+v", c)
	}
	if got := WithCandidate(Risk{Grade: R2, Need: NeedOf(R2)}, &c); got.Grade != R2 || len(got.Reasons) != 0 {
		t.Fatalf("a candidate with no difference leaves the grade: %+v", got)
	}
}

// [REQ-219][REQ-220] A candidate that drops a feed takes its objects away, which makes the change R3 when a tenth or more of the objects go.
func TestCandidateThatDropsAFeedRaisesTheGradeByTheShareOfObjectsThatGo(t *testing.T) {
	base := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed)}
	next := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed)}
	c := cndCompute(t, base, next, cndStored())
	if d := cndDelta(c, "VirtualMachine"); !c.Computed || !c.Changed || d.Base != 2 || d.Next != 0 || d.Removed != 2 || c.ObjectsRemoved() != 2 {
		t.Fatalf("the two VMs go: %+v", c)
	}
	r := WithCandidate(Risk{Grade: R2, Need: NeedOf(R2)}, &c)
	if r.Grade != R3 || r.Need.Count != 2 || r.Reasons[len(r.Reasons)-1].Code != CodeRemovedMany {
		t.Fatalf("half of the objects go, so R3 with two approvals: %+v", r)
	}
	many := Candidate{Computed: true, ObjectsBase: 100, Objects: []TypeDelta{{Type: "A", Base: 100, Removed: 5}}}
	if r := WithCandidate(Risk{Grade: R1}, &many); r.Grade != R2 || r.Reasons[0].Code != CodeObjectsRemoved {
		t.Fatalf("a few objects go: R2: %+v", r)
	}
}

// [REQ-219] A new identity rule makes other keys: the objects of the old keys go and those of the new keys come, counted by key and not by number.
func TestCandidateTellsObjectsAddedAndRemovedByKeyWhenAnIdentityRuleChanges(t *testing.T) {
	base := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed)}
	other := strings.Replace(cndServerFeed, `"identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]`,
		`"identity":[{"components":[{"property":"system_uuid","column":"serial"}],"priority":1}]`, 1)
	next := []*ingest.Plan{cndPlan(t, cndSource, other, cndVMFeed)}
	c := cndCompute(t, base, next, cndStored())
	d := cndDelta(c, "PhysicalServer")
	if d.Base != 2 || d.Next != 2 || d.Added != 2 || d.Removed != 2 || c.ObjectsNext-c.ObjectsBase != 0 {
		t.Fatalf("the same number of servers, all of them other objects: %+v", c)
	}
}

// [REQ-219] A dataset that is declared another way has records of the old declaration: the source is not computed and says why; a new source is the same.
func TestCandidateLeavesWhatItCannotComputeFromTheRecordsAndSaysWhy(t *testing.T) {
	base := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed)}
	wider := strings.Replace(cndSource, `{"name":"manufacturer"}]}`, `{"name":"manufacturer"},{"name":"extra"}]}`, 1)
	c := cndCompute(t, base, []*ingest.Plan{cndPlan(t, wider, cndServerFeed, cndVMFeed)}, cndStored())
	if !c.Computed || len(c.Incomplete) != 1 || c.Incomplete[0].Reason != IncompleteDeclaration || c.Incomplete[0].Datasets[0] != "ds_servers" || c.Changed {
		t.Fatalf("the declaration of ds_servers changed: %+v", c)
	}
	fresh := strings.Replace(cndSource, `"id":"src_cnd"`, `"id":"src_new"`, 1)
	c = cndCompute(t, base, []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed), cndPlan(t, fresh, cndVMFeed)}, cndStored())
	if len(c.Incomplete) != 1 || c.Incomplete[0].Reason != IncompleteNewSource || c.Incomplete[0].Source != "src_new" {
		t.Fatalf("a new source has no records yet: %+v", c)
	}
	if c := cndCompute(t, base, base, nil); c.Computed || c.Reason != ReasonNoRecords {
		t.Fatalf("no records to read: %+v", c)
	}
	if c := cndCompute(t, base, base, cndRecords{}); c.Computed || c.Reason != ReasonNoSource {
		t.Fatalf("the KG keeps nothing of the source: %+v", c)
	}
}

// [REQ-219] A dataset with more records than its share is a sample: the numbers are estimates, scaled by how many records there are.
func TestCandidateOfABigDatasetIsASampleWithEstimatedNumbers(t *testing.T) {
	var keys []string
	var cells [][]string
	for i := range 100 {
		id := "SV" + string(rune('A'+i/26)) + string(rune('a'+i%26))
		keys, cells = append(keys, id), append(cells, []string{id, "sn" + id, "Zorvane"})
	}
	rec := cndRecords{"src_cnd/ds_servers": {Keys: keys, Cells: cells, Total: 100}, "src_cnd/ds_vms": cndStored()["src_cnd/ds_vms"]}
	base := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed)}
	next := []*ingest.Plan{cndPlan(t, cndSource, cndVMFeed)}
	c := ComputeCandidate(context.Background(), CandidateInput{Base: base, Next: next, Records: rec, Limits: CandidateLimits{RowsPerDataset: 50, RowsTotal: 1000}})
	if !c.Computed || !c.Sampled || cndDelta(c, "PhysicalServer").Base != 100 || cndDelta(c, "PhysicalServer").Removed != 100 {
		t.Fatalf("50 of 100 records stand for 100 servers: %+v", c)
	}
	var used DatasetUse
	for _, u := range c.Datasets {
		if u.Dataset == "ds_servers" {
			used = u
		}
	}
	if used.Stored != 100 || used.Used != 50 || !used.Sampled {
		t.Fatalf("the use of the dataset is told: %+v", used)
	}
}

// [REQ-219] A computation is stopped by its time, and then there is no candidate.
func TestCandidateIsNotComputedPastItsTimeLimit(t *testing.T) {
	base := []*ingest.Plan{cndPlan(t, cndSource, cndServerFeed, cndVMFeed)}
	slow := slowRecords{cndStored()}
	c := ComputeCandidate(context.Background(), CandidateInput{Base: base, Next: base, Records: slow, Limits: CandidateLimits{Timeout: 20 * time.Millisecond}})
	if c.Computed || c.Reason != ReasonTimeLimit {
		t.Fatalf("the time ran out: %+v", c)
	}
}

type slowRecords struct{ Records }

func (s slowRecords) StoredRecords(ctx context.Context, source, dataset string, limit int) (ingest.StoredRecords, error) {
	<-ctx.Done()
	return ingest.StoredRecords{}, ctx.Err()
}

// [REQ-219] The declared change of the numbers of objects and links is set against the candidate KG beside the declared counts of items.
func TestIntentOfTheNumberOfObjectsIsSetAgainstTheCandidate(t *testing.T) {
	two := 2
	c := &Candidate{Computed: true, ObjectsBase: 4, ObjectsNext: 2, Objects: []TypeDelta{{Type: "VirtualMachine", Base: 2, Removed: 2}}}
	d := DryRun{KGEffect: definitions.KGEffectChange, Candidate: c, Types: []string{}}
	rep := CompareIntent(&definitions.Intent{ObjectsDelta: &two}, d)
	if rep.Matches || len(rep.Differences) != 1 || rep.Differences[0].Field != migrationObjectsDelta || rep.Differences[0].Observed != "-2" {
		t.Fatalf("declared +2 and the candidate shows -2: %+v", rep)
	}
	minus := -2
	if rep := CompareIntent(&definitions.Intent{ObjectsDelta: &minus}, d); !rep.Matches {
		t.Fatalf("declared -2: %+v", rep)
	}
	c.Incomplete = []Incomplete{{Source: "x", Reason: IncompleteNewSource}}
	if rep := CompareIntent(&definitions.Intent{ObjectsDelta: &two}, d); !rep.Matches {
		t.Fatalf("a candidate that left a source out is not set against numbers: %+v", rep)
	}
}

// [REQ-109] A change that breaks compatibility asks for a migration, and the migration is confirmed only by a candidate that was computed for every source.
func TestMigrationOfABreakingChangeIsAskedForAndConfirmedByTheCandidate(t *testing.T) {
	breaking := Risk{Grade: R3, Reasons: []Reason{{Code: CodeIdentityRule, Message: "the identity rule of the feed f_server changes"}}}
	if m := CheckMigration(Risk{Grade: R2, Reasons: []Reason{{Code: CodeMappingChange}}}, nil, nil); m.Required {
		t.Fatalf("an ordinary change needs none: %+v", m)
	}
	if m := CheckMigration(breaking, nil, nil); !m.Required || m.Declared || m.Verified || len(m.Breaking) != 1 {
		t.Fatalf("asked for, not written: %+v", m)
	}
	rat := &definitions.Rationale{Migration: &definitions.Migration{Summary: "servers are told apart by serial number alone; the objects keep their ids by the alias rule"}}
	if m := CheckMigration(breaking, rat, nil); !m.Declared || m.Verified || m.Differences[0].Field != migrationUnavailable {
		t.Fatalf("written, not confirmed (no candidate): %+v", m)
	}
	c := &Candidate{Computed: true, ObjectsBase: 4, ObjectsNext: 4}
	if m := CheckMigration(breaking, rat, c); !m.Verified {
		t.Fatalf("written and confirmed: %+v", m)
	}
	one := 1
	rat.Intent = &definitions.Intent{ObjectsDelta: &one}
	if m := CheckMigration(breaking, rat, c); m.Verified || m.Differences[0].Field != migrationObjectsDelta {
		t.Fatalf("declared +1 and the candidate shows 0: %+v", m)
	}
	c.Incomplete = []Incomplete{{Source: "x", Reason: IncompleteDeclaration}}
	if m := CheckMigration(breaking, rat, c); m.Verified || m.Differences[0].Field != migrationIncomplete {
		t.Fatalf("a source was left out: %+v", m)
	}
}

// [REQ-594] A change that takes a property away or removes an edge definition tells the saved queries of the head that name it.
func TestSavedQueriesThatNameWhatAChangeTakesAwayAreListed(t *testing.T) {
	before := `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.server"},"properties":[` +
		`{"id":"pr.server.rack_u","attr_no":9001,"name":"rack_u","value_type":"vt.integer","change_class":"slow"},` +
		`{"id":"pr.server.owner","attr_no":9002,"name":"owner","value_type":"vt.string","change_class":"slow"}]}`
	after := strings.Replace(before, `{"id":"pr.server.rack_u","attr_no":9001,"name":"rack_u","value_type":"vt.integer","change_class":"slow"},`, "", 1)
	entries := []definitions.BranchEntry{
		{ItemID: "ov.ot.server", Kind: model.OverlayKind, Op: definitions.OpModify, Body: []byte(after)},
		{ItemID: definitions.EdgeItemPrefix + "rack-edges", Kind: definitions.KindEdgeDefinition, Op: definitions.OpRemove},
	}
	base := func(id string) (definitions.ResolvedItem, bool) {
		if id == "ov.ot.server" {
			return definitions.ResolvedItem{ItemID: id, Kind: model.OverlayKind, Body: []byte(before)}, true
		}
		return definitions.ResolvedItem{}, false
	}
	queries := []QueryRef{
		{ID: "by-rack", SQL: `SELECT name, RACK_U FROM physical_server WHERE rack_u > :min`},
		{ID: "owners", SQL: `SELECT owner FROM physical_server`},
		{ID: "reach", SQL: `SELECT * FROM reachable(1, ARRAY['rack_edges'])`},
	}
	edge := func(id string) string { return strings.ReplaceAll(id, "-", "_") }
	got := BrokenQueries(entries, base, queries, edge)
	if len(got) != 2 || got[0].ID != "by-rack" || got[0].Names[0] != "rack_u" || got[1].ID != "reach" || got[1].Names[0] != "rack_edges" || got[0].Certainty != queryByName {
		t.Fatalf("by-rack names rack_u and reach names the view of the removed edge, owners names nothing that goes: %+v", got)
	}
	if got := BrokenQueries(nil, base, queries, edge); len(got) != 0 {
		t.Fatalf("no change, nothing breaks: %+v", got)
	}
}

// [REQ-592][REQ-600] A saved query and an edge definition have grades of their own: no result in the KG changes, and a removal or a change may break callers.
func TestGradesOfQueryAndEdgeDefinitions(t *testing.T) {
	cases := []struct {
		kind  string
		op    definitions.Op
		grade Grade
		code  string
	}{
		{definitions.KindSavedQuery, definitions.OpAdd, R1, CodeQueryDefinition},
		{definitions.KindSavedQuery, definitions.OpModify, R1, CodeQueryDefinition},
		{definitions.KindSavedQuery, definitions.OpRemove, R2, CodeQueryRemoved},
		{definitions.KindEdgeDefinition, definitions.OpAdd, R1, CodeEdgeAdded},
		{definitions.KindEdgeDefinition, definitions.OpModify, R2, CodeEdgeChanged},
		{definitions.KindEdgeDefinition, definitions.OpRemove, R2, CodeEdgeChanged},
	}
	for _, c := range cases {
		r := Assess(Input{Entries: []definitions.BranchEntry{entry(c.kind, c.op, `{}`)}})
		if r.Grade != c.grade || r.Reasons[0].Code != c.code || r.KGEffect || r.Floor != "" {
			t.Errorf("%s %s: want %s %s with no effect on the KG: %+v", c.kind, c.op, c.grade, c.code, r)
		}
	}
}

// [REQ-478] [REQ-219] The candidate of a mapping of several sources is computed for each source it reads: the objects of both sources are counted, and
// a change on the slice of one source shows only in that source's objects.
func TestCandidateFollowsTheSlicesOfAMappingOfSeveralSources(t *testing.T) {
	second := strings.Replace(cndSource, `"src_cnd"`, `"src_two"`, 1)
	servers := cndPlan(t, cndSource, cndServerFeed)
	vms := cndPlan(t, second, cndVMFeed)
	rec := cndStored()
	rec["src_two/ds_vms"] = rec["src_cnd/ds_vms"]
	base := []*ingest.Plan{servers, vms}
	same := cndCompute(t, base, base, rec)
	if !same.Computed || same.Changed || same.ObjectsBase != 4 || same.ObjectsNext != 4 {
		t.Fatalf("want the objects of both sources counted: %+v", same)
	}
	c := cndCompute(t, base, []*ingest.Plan{vms}, rec)
	if !c.Computed || !c.Changed || c.ObjectsBase != 4 || cndDelta(c, "PhysicalServer").Base != 2 || cndDelta(c, "PhysicalServer").Next != 0 || cndDelta(c, "VirtualMachine").Next != 2 {
		t.Fatalf("a slice that goes takes only the objects of its source: %+v", c)
	}
}
