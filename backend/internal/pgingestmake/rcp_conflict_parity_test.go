package pgingestmake

import (
	"context"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"sort"
	"strings"
	"testing"
	"time"
)

// rcpConflictsOf is the conflicts the new flow wrote for the run, as dataset/key.
func rcpConflictsOf(s *pgingestrig.RdfSetup, t *testing.T) []string {
	t.Helper()
	return pgingestrig.ExpList(s.E, t, fmt.Sprintf(`SELECT d.dataset_id || '/' || c.key FROM "s_%[1]d".calc_problem p JOIN "s_%[1]d".calc_record c ON c.rid = p.rid
		JOIN source_dataset d ON d.dataset_no = c.dataset_no WHERE p.kind = 'source_conflict' ORDER BY 1`, s.Ref.KGNo))
}

// [REQ-974]
func TestRcpTheSourceConflictsAreTheOnesTheOldPipelineReportsFromTheSameCaptures(t *testing.T) {
	o := pgingestrig.RcpOldNew(t, idnMoreSource, idnMoreMapping)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, idnMoreSource, idnMoreMapping))
	total := 0
	for n, st := range idnMoreSteps() {
		at := pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour)
		texts := pgingestrig.PgiTexts{"ds_a": idnMoreTexts(st.a, true), "ds_b": idnMoreTexts(st.b, false)}
		for name, text := range texts {
			o.Fetch.Text[name] = text
		}
		o.Clock.Set(at)
		report, err := o.Runner.Run(context.Background(), o.Plan, o.Kg.ID)
		if err != nil {
			t.Fatalf("the old run: %v", err)
		}
		var old []string
		for _, p := range report.Problems {
			if p.Kind == ingest.ProblemSourceConflict {
				old = append(old, p.Dataset+"/"+p.Key)
			}
		}
		sort.Strings(old)
		l, _ := pgingestrig.IdnPipeline(s, t, texts, at, 0)
		pgingestrig.RcpExpand(s, t, l, true)
		start := pgingestrig.RcpStart(s, 0, 0)
		start.Seen = at.UTC().Format(time.RFC3339)
		if _, err := ingest.RunRecompute(s.E.Ctx, s.E.St, l, start, ingest.NewObjectComputer(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan}, pgingestrig.RcpHasher(t, s), start)); err != nil {
			t.Fatal(err)
		}
		got := rcpConflictsOf(s, t)
		total += len(got)
		if strings.Join(old, " ") != strings.Join(got, " ") {
			t.Errorf("step %d: the old pipeline reports %v, the new flow %v", n, old, got)
		}
		pgingestrig.RcpApply(s, t)
		s.RdfSettle(t, l)
	}
	if total == 0 {
		t.Fatal("the case has no conflict: it does not compare anything")
	}
}
