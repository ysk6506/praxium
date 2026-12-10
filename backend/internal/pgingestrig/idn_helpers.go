package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"strings"
	"time"
)

// idnStart is the start of the identification of the plan, with the sizes of a unit given (0 is the default).
func IdnStart(s *RdfSetup, size, pages int) ingest.IdentifyStart {
	return ingest.IdentifyStart{Feeds: s.Plan.IdentifyFeeds(s.Ref.SrcNo), Schemes: s.Plan.SchemeNumbers(), BucketRows: size, Pages: pages}
}

// idnPipeline receives the datasets, compares them with the raw records and identifies the records of the run.
func IdnPipeline(s *RdfSetup, t TB, texts PgiTexts, at time.Time, size int) (ingest.RunLease, ingest.IdentifyCounts) {
	t.Helper()
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
	if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: texts, Plan: s.Plan, Options: ingest.PageOptions{MaxRows: 2}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(at, size)); err != nil {
		t.Fatal(err)
	}
	keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
	counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, IdnStart(s, size, 1), keys)
	if err != nil {
		t.Fatal(err)
	}
	return l, counts
}

// idnObject is an object of the computation: what a record is bound to.
type IdnBound struct {
	Dataset string
	Key     string
	Feed    int
	Obj     int64
	Ref     string
	IsNew   bool
}

func IdnBounds(s *RdfSetup, t TB) []IdnBound {
	t.Helper()
	k := s.Ref.KGNo
	rows, err := s.E.Admin.QueryContext(s.E.Ctx, fmt.Sprintf(`SELECT d.dataset_id, c.key, b.feed_no, b.obj_no, COALESCE(o.ref, n.ref), b.is_new
		FROM "s_%d".calc_bind b JOIN "s_%d".calc_record c ON c.rid = b.rid JOIN source_dataset d ON d.dataset_no = c.dataset_no
		LEFT JOIN "s_%d".object o ON o.obj_no = b.obj_no LEFT JOIN "s_%d".calc_newobj n ON n.obj_no = b.obj_no ORDER BY d.dataset_id, c.key, b.feed_no`, k, k, k, k))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []IdnBound
	for rows.Next() {
		var b IdnBound
		if err := rows.Scan(&b.Dataset, &b.Key, &b.Feed, &b.Obj, &b.Ref, &b.IsNew); err != nil {
			t.Fatal(err)
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// idnApply does to the registry and the identification index what the apply will do with what the identification made, so that the
// next run finds the objects of this one: the new objects, the keys, and the references of the records (it is not the apply: it is what
// a test of the identification needs of it).
func IdnApply(s *RdfSetup, t TB) {
	t.Helper()
	k := s.Ref.KGNo
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".object (obj_no, ref, type_no, name, min_grade, seq_from) SELECT obj_no, ref, type_no, ref, 0, 1 FROM "s_%d".calc_newobj`, k, k))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".object_key (type_no, ctx_no, sig_hash, obj_no, bound_seq) SELECT type_no, ctx_no, sig_hash, obj_no, 1 FROM "s_%d".calc_newkey`, k, k))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable)
		SELECT c.src_no, c.dataset_no, c.key, r.role, r.def_no, r.sub, r.lookup_hash, r.target_no, r.state, false FROM "s_%d".calc_ref r JOIN "s_%d".calc_record c ON c.rid = r.rid
		ON CONFLICT (src_no, dataset_no, key, role, def_no, sub) DO UPDATE SET target_no = excluded.target_no, state = excluded.state`, k, k, k))
}

func IdnJoin(rows ...string) string { return strings.Join(rows, "\n") + "\n" }
