package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

const ExpTypeFromOne = 7001

const ExpTypeToOne = 7002

const ExpTypeFree = 7003

func ExpCards() []ingest.ExpandCard {
	return []ingest.ExpandCard{{LinkTypeNo: ExpTypeFromOne, FromOne: true}, {LinkTypeNo: ExpTypeToOne, ToOne: true}}
}

// expApply does to the registry, the index and the references what the later steps will do with what the run made, so that the next run
// finds it: the new objects and keys, the references of the records the run read (the ones it read again are written over), the keys of
// the ends of the links, and the retirement of the candidates and the return of the objects that are bound again.
func ExpApply(s *RdfSetup, t TB) {
	t.Helper()
	k := s.Ref.KGNo
	for _, q := range []string{
		`INSERT INTO "s_%[1]d".object (obj_no, ref, type_no, name, min_grade, seq_from) SELECT obj_no, ref, type_no, ref, 0, 1 FROM "s_%[1]d".calc_newobj`,
		`INSERT INTO "s_%[1]d".object_key (type_no, ctx_no, sig_hash, obj_no, bound_seq) SELECT type_no, ctx_no, sig_hash, obj_no, 1 FROM "s_%[1]d".calc_newkey`,
		`DELETE FROM "s_%[1]d".record_ref r USING "s_%[1]d".calc_record c WHERE c.why <> 2 AND c.src_no = r.src_no AND c.dataset_no = r.dataset_no AND c.key = r.key`,
		`INSERT INTO "s_%[1]d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable)
			SELECT c.src_no, c.dataset_no, c.key, r.role, r.def_no, r.sub, r.lookup_hash, r.target_no, r.state, r.retirable FROM "s_%[1]d".calc_ref r JOIN "s_%[1]d".calc_record c ON c.rid = r.rid
			ON CONFLICT (src_no, dataset_no, key, role, def_no, sub) DO UPDATE SET target_no = excluded.target_no, state = excluded.state, retirable = excluded.retirable`,
		`INSERT INTO "s_%[1]d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable)
			SELECT c.src_no, c.dataset_no, c.key, e.side, e.def_no, 0, e.lookup_hash, NULL, 0, false FROM "s_%[1]d".calc_end e JOIN "s_%[1]d".calc_record c ON c.rid = e.rid ON CONFLICT DO NOTHING`,
		`UPDATE "s_%[1]d".object SET retired_seq = 1 WHERE obj_no IN (SELECT obj_no FROM "s_%[1]d".calc_object WHERE why = 4)`,
		`UPDATE "s_%[1]d".object SET retired_seq = NULL WHERE obj_no IN (SELECT obj_no FROM "s_%[1]d".calc_object WHERE why = 1)`,
	} {
		s.E.Exec(t, fmt.Sprintf(q, k))
	}
}

// expList reads a column of text of a query.
func ExpList(e *PgiEnv, t TB, query string) []string {
	t.Helper()
	rows, err := e.Admin.QueryContext(e.Ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// expObjOf is the number of the object a record is bound to by the references that are kept.
func ExpObjOf(s *RdfSetup, t TB, dataset, key string) int64 {
	t.Helper()
	return int64(s.E.Count(t, fmt.Sprintf(`SELECT target_no FROM "s_%d".record_ref WHERE dataset_no = $1 AND key = $2 AND role = 1`, s.Ref.KGNo), s.RdfNo(dataset), key))
}

// expRefOf is the id of the object of a record.
func ExpRefOf(s *RdfSetup, t TB, dataset, key string) string {
	t.Helper()
	return s.E.Text(t, fmt.Sprintf(`SELECT o.ref FROM "s_%d".object o WHERE o.obj_no = $1`, s.Ref.KGNo), ExpObjOf(s, t, dataset, key))
}

// expPutLink puts a link to the KG, and expPutFrom the reference of a record to the link it made.
func ExpPutLink(s *RdfSetup, t TB, no int64, typ int, src, dst int64) {
	t.Helper()
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".link (link_no, ref, type_no, src, dst, grade, basis, content_hash, row_hash, seq_from) VALUES ($1, $2, $3, $4, $5, 'declared', 'declared', '\x00', '\x00', 1)`, s.Ref.KGNo),
		no, fmt.Sprintf("link-%d", no), typ, src, dst)
}
