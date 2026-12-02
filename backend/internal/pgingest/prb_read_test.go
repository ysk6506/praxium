package pgingest

import (
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The tests of the read of the problems of a source (ADR-0139). Every helper starts with prb, so that none meets a name of another test
// file of this folder.

// prbPut writes a problem of a record of the source of the setup.
func prbPut(s *rdfSetup, t *testing.T, src int64, dataset, key, field, kind, reason string) {
	t.Helper()
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_problem (src_no, dataset_no, key, def_no, field, kind, reason) VALUES ($1, $2, $3, 0, $4, $5, $6)`, s.ref.KGNo),
		src, s.rdfNo(dataset), key, field, kind, reason)
}

// The problems of a source come in the order of the dataset, the key, the field, the kind and the reason, at most as many as asked, with
// how many there are; another source's problems are not among them, a source that is not put to the KG has none, and a limit out of
// bounds is refused.
//
// [REQ-998]
func TestPrbTheProblemsOfASourceComeInOrderUpToTheLimitWithHowManyThereAre(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, pgiSourceJSON, pgiMappingJSON))
	prbPut(s, t, s.ref.SrcNo, "ds_servers", "SV2", "serial", "missing_identity", "no serial")
	prbPut(s, t, s.ref.SrcNo, "ds_places", "9", "", "duplicate_key", "twice")
	prbPut(s, t, s.ref.SrcNo, "ds_servers", "SV1", "power_state", "invalid_value", "not a state")
	prbPut(s, t, s.ref.SrcNo, "ds_servers", "SV1", "", "missing_identity", "no key")
	prbPut(s, t, s.ref.SrcNo+1000, "ds_servers", "SV0", "", "missing_identity", "of another source")
	got, total, err := s.e.st.SourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, 3)
	if err != nil {
		t.Fatal(err)
	}
	want := "[{ds_places 9  duplicate_key twice} {ds_servers SV1  missing_identity no key} {ds_servers SV1 power_state invalid_value not a state}]"
	if fmt.Sprint(got) != want || total != 4 {
		t.Fatalf("got %v (%d in all), want %s (4)", got, total, want)
	}
	if none, n, err := s.e.st.SourceProblems(s.e.ctx, s.kg.ID, "src_not_put", 20); err != nil || len(none) != 0 || n != 0 {
		t.Fatalf("a source that is not put to the KG: %v %d %v", none, n, err)
	}
	other, err := kernel.ParseID[graph.KGKind]("kg-00000000000000ff")
	if err != nil {
		t.Fatal(err)
	}
	if none, n, err := s.e.st.SourceProblems(s.e.ctx, other, s.plan.Source.ID, 20); err != nil || len(none) != 0 || n != 0 {
		t.Fatalf("a KG that is not there: %v %d %v", none, n, err)
	}
	for _, bad := range []int{-1, MaxSourceProblems + 1} {
		if _, _, err := s.e.st.SourceProblems(s.e.ctx, s.kg.ID, s.plan.Source.ID, bad); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("the limit %d: %v", bad, err)
		}
	}
}
