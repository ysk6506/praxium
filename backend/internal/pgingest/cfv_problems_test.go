package pgingest

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The read of the record problems of a source a page at a time (ADR-0148 decision 10, ADR-0154), and the reasons of the safeguards kept for a
// run they let go on. Every helper here starts with cfv, so that none meets a name of another test file of this folder; they declare no
// method.

// cfvProblems are problems of the source of the pgi plan, in no order: two datasets, a key with problems of several fields, and five
// problems of one field and one kind of one record (a group a page may end in the middle of).
var cfvProblems = []ingest.RecordProblem{
	{Dataset: "ds_servers", Key: "SV2", Field: "serial", Kind: "missing_identity", Reason: "no serial"},
	{Dataset: "ds_places", Key: "9", Field: "", Kind: "duplicate_key", Reason: "twice"},
	{Dataset: "ds_servers", Key: "SV1", Field: "power_state", Kind: "source_conflict", Reason: "e lost"},
	{Dataset: "ds_servers", Key: "SV1", Field: "power_state", Kind: "source_conflict", Reason: "a lost"},
	{Dataset: "ds_servers", Key: "SV1", Field: "power_state", Kind: "invalid_value", Reason: "not a state"},
	{Dataset: "ds_servers", Key: "SV1", Field: "power_state", Kind: "source_conflict", Reason: "c lost"},
	{Dataset: "ds_servers", Key: "SV1", Field: "", Kind: "missing_identity", Reason: "no key"},
	{Dataset: "ds_servers", Key: "SV1", Field: "power_state", Kind: "source_conflict", Reason: "b lost"},
	{Dataset: "ds_servers", Key: "SV1", Field: "power_state", Kind: "source_conflict", Reason: "d lost"},
	{Dataset: "ds_places", Key: "10", Field: "rack", Kind: "source_conflict", Reason: "the rack lost"},
	{Dataset: "ds_servers", Key: "SV1\x1fb", Field: "", Kind: "duplicate_key", Reason: "a key of two parts"},
}

// cfvPutAll writes the problems to the source of the setup, in the order given.
func cfvPutAll(s *rdfSetup, t *testing.T, list []ingest.RecordProblem) {
	t.Helper()
	for _, p := range list {
		prbPut(s, t, s.ref.SrcNo, p.Dataset, p.Key, p.Field, p.Kind, p.Reason)
	}
}

// cfvText is problems as one text, one to a line.
func cfvText(list []ingest.RecordProblem) string {
	var out []string
	for _, p := range list {
		out = append(out, fmt.Sprintf("%s/%s/%s/%s/%s", p.Dataset, p.Key, p.Field, p.Kind, p.Reason))
	}
	return strings.Join(out, "\n")
}

// cfvPages reads every page of the query, going on from the place each ends at, and gives what they hold together and how many pages.
func cfvPages(s *rdfSetup, t *testing.T, q ingest.ProblemQuery) ([]ingest.RecordProblem, int) {
	t.Helper()
	var all []ingest.RecordProblem
	pages := 0
	for {
		page, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, q)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		if len(page.Problems) > q.Limit || (q.After != nil && page.Total != -1) || !page.Attached {
			t.Fatalf("page %d: %+v", pages, page)
		}
		all = append(all, page.Problems...)
		if page.Next == nil {
			return all, pages
		}
		if len(page.Problems) != q.Limit {
			t.Fatalf("page %d is not full and has a place after it: %+v", pages, page)
		}
		q.After, q.Count = page.Next, false
	}
}

// [REQ-776]
func TestCfvThePagesOfTheProblemsOfASourceMakeTheWholeListInItsOrderWithoutAGapOrATwice(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, pgiSourceJSON, pgiMappingJSON))
	cfvPutAll(s, t, cfvProblems)
	prbPut(s, t, s.ref.SrcNo+1000, "ds_servers", "SV0", "", "missing_identity", "of another source")
	want := slices.Clone(cfvProblems)
	slices.SortFunc(want, func(a, b ingest.RecordProblem) int {
		if ingest.ProblemBefore(a, b) {
			return -1
		}
		return 1
	})
	whole, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, ingest.ProblemQuery{Limit: ingest.MaxProblemPage, Count: true})
	if err != nil || !whole.Attached || whole.Next != nil || whole.Total != len(cfvProblems) {
		t.Fatalf("the whole list: %+v %v", whole, err)
	}
	if cfvText(whole.Problems) != cfvText(want) {
		t.Fatalf("the order of the problems is\n%s\nand not\n%s", cfvText(whole.Problems), cfvText(want))
	}
	for limit := 1; limit <= len(cfvProblems)+1; limit++ {
		got, pages := cfvPages(s, t, ingest.ProblemQuery{Limit: limit, Count: true})
		if cfvText(got) != cfvText(want) || pages != max(1, (len(want)+limit-1)/limit) {
			t.Fatalf("pages of %d: %d pages that hold\n%s", limit, pages, cfvText(got))
		}
	}
	// the kinds filter the pages and the count alike
	kinds := []string{pgschema.ProblemDuplicateKey, pgschema.ProblemSourceConflict}
	var only []ingest.RecordProblem
	for _, p := range want {
		if slices.Contains(kinds, p.Kind) {
			only = append(only, p)
		}
	}
	first, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, ingest.ProblemQuery{Kinds: kinds, Limit: 2, Count: true})
	if err != nil || first.Total != len(only) || len(first.Problems) != 2 {
		t.Fatalf("the first page of two kinds: %+v %v", first, err)
	}
	if got, _ := cfvPages(s, t, ingest.ProblemQuery{Kinds: kinds, Limit: 2}); cfvText(got) != cfvText(only) {
		t.Errorf("the pages of two kinds hold\n%s", cfvText(got))
	}
	// the same problems written in another order are read the same
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_problem`, s.ref.KGNo))
	reversed := slices.Clone(cfvProblems)
	slices.Reverse(reversed)
	cfvPutAll(s, t, reversed)
	if got, _ := cfvPages(s, t, ingest.ProblemQuery{Limit: 3}); cfvText(got) != cfvText(want) {
		t.Errorf("the problems written in another order are read\n%s", cfvText(got))
	}
}

// [REQ-776]
func TestCfvAPageAfterARunChangedTheProblemsGoesOnFromItsPlaceAndAWrongQueryIsRefused(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, pgiSourceJSON, pgiMappingJSON))
	cfvPutAll(s, t, cfvProblems)
	q := ingest.ProblemQuery{Limit: 6}
	page, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, q)
	if err != nil || page.Next == nil {
		t.Fatalf("the first page: %+v %v", page, err)
	}
	// the page ends in the group of the five conflicts of SV1/power_state, after two of them (a and b)
	at := *page.Next
	if at.Dataset != "ds_servers" || at.Key != "SV1" || at.Field != "power_state" || at.Kind != "source_conflict" || at.Given != 2 {
		t.Fatalf("the place of the first page: %+v (%s)", at, cfvText(page.Problems))
	}
	// a run takes away a problem the page gave and writes one before the place and one after it
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_problem WHERE reason = 'twice'`, s.ref.KGNo))
	prbPut(s, t, s.ref.SrcNo, "ds_places", "1", "", "duplicate_key", "before the place")
	prbPut(s, t, s.ref.SrcNo, "ds_servers", "SV3", "", "duplicate_key", "after the place")
	q.After = &at
	next, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, q)
	if err != nil {
		t.Fatalf("a page after the problems changed: %v", err)
	}
	if got := cfvText(next.Problems); !strings.HasPrefix(got, "ds_servers/SV1/power_state/source_conflict/c lost\n") || strings.Contains(got, "before the place") {
		t.Errorf("the page after the change holds\n%s", got)
	}
	rest, _ := cfvPages(s, t, q)
	if text := cfvText(rest); !strings.HasSuffix(text, "ds_servers/SV3//duplicate_key/after the place") {
		t.Errorf("the pages after the change hold\n%s", text)
	}
	// what is refused: a limit out of bounds, a kind that is none, a place that gave none
	for _, bad := range []ingest.ProblemQuery{{Limit: 0}, {Limit: ingest.MaxProblemPage + 1}, {Limit: 1, Kinds: []string{"no_such_kind"}},
		{Limit: 1, After: &ingest.ProblemPlace{Dataset: "ds_servers"}}} {
		if _, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, bad); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("the query %+v: %v", bad, err)
		}
	}
	// a source that is not put to the KG, and a KG that is not there, have no problem and are not attached
	other, err := kernel.ParseID[graph.KGKind]("kg-00000000000000fe")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		kg     graph.KGID
		source string
	}{{s.kg.ID, "src_not_put"}, {other, s.plan.Source.ID}} {
		got, err := s.e.st.ReadSourceProblems(s.e.ctx, c.kg, c.source, ingest.ProblemQuery{Limit: 5, Count: true})
		if err != nil || got.Attached || len(got.Problems) != 0 || got.Next != nil || got.Total != 0 {
			t.Errorf("%s of %s: %+v %v", c.source, c.kg, got, err)
		}
	}
	// the command line's read is the first page, counted, and a limit of 0 counts only
	if list, total, err := s.e.st.SourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, 0); err != nil || list != nil || total != len(cfvProblems)+1 {
		t.Errorf("a limit of 0: %v %d %v", list, total, err)
	}
}

// [REQ-776]
func TestCfvTheKindsOfTheCoreAreTheClosedListOfTheStore(t *testing.T) {
	if got, want := strings.Join(ingest.RecordProblemKinds(), ","), strings.Join(pgschema.ProblemKinds(), ","); got != want {
		t.Errorf("the kinds of the core are %s and the store's %s", got, want)
	}
}

// cfvSeed writes, in the database, two problems of each of n records of a dataset of the source, and one problem of n records of the other
// dataset, and gathers the statistics.
func cfvSeed(s *rdfSetup, t *testing.T, n int) {
	t.Helper()
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_problem (src_no, dataset_no, key, def_no, field, kind, reason)
		SELECT $1, $2, 'K' || lpad(g::text, 7, '0'), 0, f, 'invalid_value', 'wrong ' || f FROM generate_series(1, $3) g, unnest(ARRAY['a', 'b']) f`, s.ref.KGNo),
		s.ref.SrcNo, s.rdfNo("ds_servers"), n)
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_problem (src_no, dataset_no, key, def_no, field, kind, reason)
		SELECT $1, $2, 'P' || lpad(g::text, 7, '0'), 0, '', 'duplicate_key', 'twice' FROM generate_series(1, $3) g`, s.ref.KGNo), s.ref.SrcNo, s.rdfNo("ds_places"), n)
	s.e.exec(t, fmt.Sprintf(`ANALYZE "s_%d".record_problem`, s.ref.KGNo))
}

// [REQ-776]
func TestCfvAPageOfTheProblemsReadsItsRowsByTheIndexAndNotThePagesBeforeIt(t *testing.T) {
	reads := map[int]float64{}
	for _, n := range []int{400, 1200} {
		s := grdAlone(t, pgiPlan(t, pgiSourceJSON, pgiMappingJSON))
		cfvSeed(s, t, n)
		// the place is in the middle of the servers' problems, between the two of a record
		at := &ingest.ProblemPlace{Dataset: "ds_servers", Key: fmt.Sprintf("K%07d", n/2), Field: "a", Kind: "invalid_value", Given: 1}
		r := grdReadsOf("read a page of the problems")
		r.indexed = true
		s.e.st.prbSeen = r.grdExplain
		page, err := s.e.st.ReadSourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, ingest.ProblemQuery{After: at, Limit: 20})
		s.e.st.prbSeen = nil
		if err != nil || len(page.Problems) != 20 || page.Problems[0].Field != "b" || page.Problems[0].Key != at.Key || page.Next == nil {
			t.Fatalf("n %d: %+v %v", n, page, err)
		}
		reads[n] = r.grdOf("read a page of the problems", "record_problem")
		// the page reads its own rows, the one after them and the rows of the key it begins in: not the rows before the place
		if reads[n] > 25 || r.units["read a page of the problems"] != 2 {
			t.Errorf("n %d: a page of 20 read %v rows of the problems in %d statements", n, reads[n], r.units["read a page of the problems"])
		}
	}
	if reads[400] != reads[1200] {
		t.Errorf("what a page reads grows with the problems before it: %v", reads)
	}
}
