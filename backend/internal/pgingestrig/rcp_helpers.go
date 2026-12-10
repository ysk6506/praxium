package pgingestrig

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"time"
)

var RcpSeen = RdfT0.Add(2 * time.Hour).UTC().Format(time.RFC3339)

// rcpHasher is the hasher of the contents the tests make the objects with.
func RcpHasher(t TB, s *RdfSetup) *graph.ContentHasher {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	return graph.NewContentHasher(reg, graph.NewTestKeyProvider("rcp"), s.Kg.ID)
}

// rcpStart is the start of the computation of the objects, with the sizes of a page given (0 is the default).
func RcpStart(s *RdfSetup, lines, objectMax int) ingest.RecomputeStart {
	return ingest.RecomputeStart{Lines: lines, ObjectMax: objectMax, Seen: RcpSeen, Schemes: s.Plan.SchemeNumbers()}
}

// rcpMaker is the computer of the objects of the plan of the setup.
func RcpMaker(t TB, s *RdfSetup, lines, objectMax int) *ingest.ObjectComputer {
	t.Helper()
	return ingest.NewObjectComputer(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan}, RcpHasher(t, s), RcpStart(s, lines, objectMax))
}

// rcpDo does the computation of the objects of a run whose expansion is done, from where it stands.
func RcpDo(s *RdfSetup, t TB, l ingest.RunLease, lines, objectMax int) ingest.RecomputeCounts {
	t.Helper()
	counts, err := ingest.RunRecompute(s.E.Ctx, s.E.St, l, RcpStart(s, lines, objectMax), RcpMaker(t, s, lines, objectMax))
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

// rcpExpand does the expansion of a run whose identification is done.
func RcpExpand(s *RdfSetup, t TB, l ingest.RunLease, full bool) {
	t.Helper()
	if _, err := ingest.RunExpand(s.E.Ctx, s.E.St, l, ingest.ExpandStart{Full: full, Cards: s.Plan.ExpandCards(), Feeds: ExpFeeds(s)}); err != nil {
		t.Fatal(err)
	}
}
