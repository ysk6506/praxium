package pgingestmeasure

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"testing"
)

// the statements of the computation that read the lines, by what they say they do
var rcpSharedWhats = []string{"read the objects", "read the lines of the objects", "read the claims of the lines"}

// rcpRowsRead is the rows each statement of the computation read for m, and the report.
func rcpRowsRead(t *testing.T, m int) (map[string]float64, ingest.RecomputeCounts) {
	t.Helper()
	s, l := pgingestrig.RcpShared(t, m)
	p := &pgingestrig.IdnPlans{Most: map[string]*pgingestrig.IdnRead{}}
	s.E.St.RcpSeen = p.IdnHook
	counts := pgingestrig.RcpDo(s, t, l, 100*m, 0)
	out := map[string]float64{}
	for what, read := range p.Most {
		for _, n := range read.Rows {
			out[what] += n
		}
	}
	return out, counts
}

// [REQ-936]
func TestRcpWhatManyRecordsOfAnObjectShareIsReadOnceSoTheRowsReadGoWithTheNumberOfLines(t *testing.T) {
	const m = 150
	small, counts := rcpRowsRead(t, m)
	big, bigCounts := rcpRowsRead(t, 3*m)
	if counts.Objects != m+1 || counts.Lines != 4*m || bigCounts.Objects != 3*m+1 || bigCounts.Lines != 12*m {
		t.Errorf("%+v %+v", counts, bigCounts)
	}
	for _, what := range rcpSharedWhats {
		a, b := small[what], big[what]
		t.Logf("%s: %d objects %.0f rows, %d objects %.0f rows", what, m+1, a, 3*m+1, b)
		if a < float64(counts.Lines) && what == "read the lines of the objects" {
			t.Errorf("%s: read %.0f rows, fewer than the lines", what, a)
		}
		if b > 3.4*a {
			t.Errorf("%s: %.0f rows for %d lines and %.0f for %d: more than three times as many", what, a, counts.Lines, b, bigCounts.Lines)
		}
	}
}
