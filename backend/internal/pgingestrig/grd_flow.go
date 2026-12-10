package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"time"
)

// grdAt is the time of the n-th run of a test: 13 hours apart, so that a record not shown for three runs waits more than a day and retires.
func GrdAt(n int) time.Time { return RdfT0.Add(time.Duration(n) * 13 * time.Hour) }

// grdGo opens a run of the texts by the server at the time and runs it with the guard given.
func GrdGo(v *FlwServer, t TB, texts PgiTexts, at time.Time, guard ingest.Guard) (ingest.RunLease, ingest.FlowResult) {
	t.Helper()
	v.Clock.Set(at)
	v.Guard = guard
	l := FlwOpen(v, t)
	res, err := FlwFlowOf(v, texts).Run(v.S.E.Ctx, l, nil)
	if err != nil {
		t.Fatalf("the run at %s: %v", at, err)
	}
	return l, res
}

// grdSafeguard is the safeguards of the policy given (made with what it accepts), counting on the store of the setup.
func GrdSafeguard(s *RdfSetup, t TB, policy func([]string) (ingest.GuardPolicy, error), accept ...string) *ingest.Safeguard {
	t.Helper()
	p, err := policy(accept)
	if err != nil {
		t.Fatal(err)
	}
	return &ingest.Safeguard{Policy: p, Live: s.E.St}
}

// grdContent is what the KG holds, by the ids of its objects and the ends of its links (not the ids of the links, which come of the history
// of the references): the objects with their type and name, the links by their ends and type, and the identifiers.
func GrdContent(s *RdfSetup, t TB) string {
	t.Helper()
	k := s.Ref.KGNo
	return s.E.Text(t, fmt.Sprintf(`SELECT string_agg(x, E'\n' ORDER BY x) FROM (
		SELECT 'o ' || ref || ' ' || type_no || ' ' || name || CASE WHEN retired_seq IS NULL THEN '' ELSE ' retired' END AS x FROM "s_%[1]d".object
		UNION ALL SELECT 'l ' || a.ref || ' ' || l.type_no || ' ' || b.ref FROM "s_%[1]d".link l JOIN "s_%[1]d".object a ON a.obj_no = l.src JOIN "s_%[1]d".object b ON b.obj_no = l.dst
		UNION ALL SELECT 'i ' || o.ref || ' ' || i.scheme || '=' || i.value FROM "s_%[1]d".object_identifier i JOIN "s_%[1]d".object o ON o.obj_no = i.obj_no WHERE i.seq_to IS NULL) y`, k))
}

// grdCounts is a part of the counts of a run, as text.
func GrdCounts(s *RdfSetup, t TB, run int64, path string) string {
	t.Helper()
	return s.E.Text(t, `SELECT counts #>> $2::text[] FROM sync_run WHERE run_no = $1`, run, "{"+path+"}")
}
