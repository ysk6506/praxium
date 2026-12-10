package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// rcpShared makes m small objects and one big object, with the lines under them, in a run whose expansion is done.
func RcpShared(t TB, m int) (*RdfSetup, ingest.RunLease) {
	t.Helper()
	return RcpSharedWith(t, m, IdnServerMapping)
}

func RcpSharedWith(t TB, m int, mapping string) (*RdfSetup, ingest.RunLease) {
	t.Helper()
	s := RdfNew(t, PgiPlan(t, IdnServerSource, mapping))
	l := s.RdfComputing(t, "server-a", map[string]ingest.Coverage{"ds_s": ingest.CoverageComplete})
	k, src, ds := s.Ref.KGNo, s.Ref.SrcNo, s.RdfNo("ds_s")
	typeNo := s.Plan.IdentifyFeeds(src)[0].TypeNo
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_owner (run_no) VALUES ($1)`, k), l.No)
	s.E.Exec(t, `UPDATE sync_run SET calc_job = $2, counts = counts || '{"expand":{"rule":"done"}}'::jsonb WHERE run_no = $1`, l.No, pgschema.CalcJobExpand)
	// the small objects have the numbers 1 to m, the big one m + 1
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%[1]d".object (obj_no, ref, type_no, name, min_grade, seq_from) SELECT i, 'obj-' || i, %[2]d, 'n' || i, 0, 1 FROM generate_series(1, %[3]d) i`, k, typeNo, m+1))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_object (obj_no, why) SELECT i, %d FROM generate_series(1, %d) i`, k, pgschema.ObjectWhyIdentified, m+1))
	// three records for each small object and m for the big one, every record of an object with the same cells, so the object has one value
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate)
		SELECT $1::int, $2::int, 'r' || o || '-' || j, '\x00'::bytea, ARRAY['n' || o, 'sn' || o, 'Zorvane', 'u' || o], d.decl_rev, 1, 0::smallint
		FROM generate_series(1, %d) o CROSS JOIN generate_series(1, 3) j CROSS JOIN source_dataset d WHERE d.dataset_no = $2 AND o <= %d
		UNION ALL SELECT $1::int, $2::int, 'b' || j, '\x00'::bytea, ARRAY['big', 'snb', 'Zorvane', 'ub'], d.decl_rev, 1, 0::smallint
		FROM generate_series(1, %d) j CROSS JOIN source_dataset d WHERE d.dataset_no = $2`, PgiTable(s.Ref, pgschema.TableRawRecord), m+1, m, m), src, ds)
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, target_no, state, retirable)
		SELECT src_no, dataset_no, key, %d, 0, 0, CASE WHEN key LIKE 'b%%' THEN %d ELSE split_part(substr(key, 2), '-', 1)::bigint END, %d, false FROM %s`,
		k, pgschema.RefRoleIdentity, m+1, pgschema.RefResolved, PgiTable(s.Ref, pgschema.TableRawRecord)))
	// the references of other objects, many more than these, as a KG has: they are not the lines of any object of the run
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, target_no, state, retirable)
		SELECT $1::int, $2::int, 'z' || i, %d, 0, 0, 1000000 + i, %d, false FROM generate_series(1, %d) i`, k, pgschema.RefRoleIdentity, pgschema.RefResolved, 30*m), src, ds)
	for _, table := range []string{pgschema.TableRecordRef, pgschema.TableObject, pgschema.TableCalcObject} {
		s.E.Exec(t, fmt.Sprintf(`ANALYZE "s_%d"."%s"`, k, table))
	}
	s.E.Exec(t, fmt.Sprintf(`ANALYZE %s`, PgiTable(s.Ref, pgschema.TableRawRecord)))
	return s, l
}
