package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"strings"
)

// lkoRanked is the definition of a source with the rank given (a negative rank leaves the field out).
func LkoRanked(src string, rank int) string {
	if rank < 0 {
		return src
	}
	return strings.Replace(src, `"adapter":"file"`, fmt.Sprintf(`"rank":%d,"adapter":"file"`, rank), 1)
}

// lkoTwo is a KG with the two sources of the links attached with the ranks given (the second one finds the rack and the server the first
// makes, rclMappingB), the second attached first when bFirst, so that its number is the smaller one.
func LkoTwo(t TB, rankA, rankB int, bFirst bool) RclKnown {
	t.Helper()
	planA, planB := PgiPlan(t, LkoRanked(RclSourceA, rankA), RclMappingA), PgiPlan(t, LkoRanked(RclSourceB, rankB), RclMappingB)
	var a, b *RdfSetup
	if bFirst {
		b = RdfNew(t, planB)
		a = &RdfSetup{E: b.E, Kg: b.Kg, Plan: planA, Ref: b.E.Attach(t, b.Kg, planA)}
	} else {
		a = RdfNew(t, planA)
		b = &RdfSetup{E: a.E, Kg: a.Kg, Plan: planB, Ref: a.E.Attach(t, a.Kg, planB)}
	}
	return RclKnown{A: a, B: b, Plans: map[int64]*ingest.Plan{a.Ref.SrcNo: a.Plan, b.Ref.SrcNo: b.Plan}}
}
