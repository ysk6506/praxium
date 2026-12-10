package pgingestrig

import (
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// expShared makes the records and references of m of each of seven kinds of sharing in a run that has finished its identification.
func ExpShared(t TB, m int) (*RdfSetup, ingest.RunLease) {
	t.Helper()
	s := RdfNew(t, PgiPlan(t, IdnServerSource, IdnServerMapping))
	l := s.RdfComputing(t, "server-a", map[string]ingest.Coverage{"ds_s": ingest.CoverageComplete})
	k, src, ds := s.Ref.KGNo, s.Ref.SrcNo, s.RdfNo("ds_s")
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_owner (run_no) VALUES ($1)`, k), l.No)
	s.E.Exec(t, `UPDATE sync_run SET calc_job = $2, counts = counts || '{"identify":{"phase":"done"}}'::jsonb WHERE run_no = $1`, l.No, pgschema.CalcJobIdentify)
	rec := func(prefix string, why int16) {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_record (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why)
			SELECT $1, $2, $3 || i, '{x}', '\x00', 0, 1, 0, %d FROM generate_series(1, %d) i`, k, why, m), src, ds, prefix)
	}
	raw := func(prefix string) {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate)
			SELECT $1, $2, $3 || i, '\x00', '{x}', 0, 1, 0 FROM generate_series(1, %d) i`, PgiTable(s.Ref, pgschema.TableRawRecord), m), src, ds, prefix)
	}
	ref := func(prefix string, role int16, hash, target string, retirable bool) {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state, retirable)
			SELECT $1, $2, $3 || i, %d, 0, 0, %s, %s, 0, %t FROM generate_series(1, %d) i`, k, role, hash, target, retirable, m), src, ds, prefix)
	}
	// an end key that m records give, and m records read
	rec("T", pgschema.CalcWhyChanged)
	ref("T", pgschema.RefRoleLinkTo, `'\x01'::bytea`, "NULL::bigint", false)
	raw("F")
	ref("F", pgschema.RefRoleLinkFrom, `'\x01'::bytea`, "NULL::bigint", false)
	// an object that m records are bound to, that has a link of a type that holds its start to one, made by m records
	rec("R", pgschema.CalcWhyChanged)
	ref("R", pgschema.RefRoleIdentity, "NULL::bytea", "5::bigint", false)
	// an object that m records were bound to, that the feeds that made it may retire, and that none of them is bound to now
	rec("Q", pgschema.CalcWhyChanged)
	ref("Q", pgschema.RefRoleIdentity, "NULL::bytea", "7::bigint", true)
	ExpPutLink(s, t, 9100, ExpTypeFromOne, 5, 6)
	raw("P")
	ref("P", pgschema.RefRoleLinkFrom, "NULL::bytea", "9100::bigint", false)
	// an identifier that m records claim, each for an object of its own
	rec("C", pgschema.CalcWhyChanged)
	ref("C", pgschema.RefRoleClaim, `'\x02'::bytea`, "100 + i::bigint", false)
	// an end key that m records give now (their ends are in calc_end), and m records read it
	rec("K", pgschema.CalcWhyChanged)
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_end (rid, def_no, side, lookup_hash, held) SELECT rid, 0, %d, '\x03', false FROM "s_%d".calc_record WHERE key LIKE 'K%%'`, k, pgschema.RefRoleLinkTo, k))
	raw("G")
	ref("G", pgschema.RefRoleLinkFrom, `'\x03'::bytea`, "NULL::bigint", false)
	// an object that m records are bound to, at which a link of a type that holds its end to one ends, made by m records
	rec("S", pgschema.CalcWhyChanged)
	ref("S", pgschema.RefRoleIdentity, "NULL::bytea", "11::bigint", false)
	ExpPutLink(s, t, 9300, ExpTypeToOne, 12, 11)
	raw("U")
	ref("U", pgschema.RefRoleLinkFrom, "NULL::bytea", "9300::bigint", false)
	// m links that start at the object to retire (each made by a record of its own), and m that end at it
	for i, kind := range []struct {
		prefix string
		from   string
		to     string
	}{{"V", "7", "1000 + i"}, {"W", "2000 + i", "7"}} {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".link (link_no, ref, type_no, src, dst, grade, basis, content_hash, row_hash, seq_from)
			SELECT %d + i, 'link-%s' || i, %d, %s, %s, 'declared', 'declared', '\x00', '\x00', 1 FROM generate_series(1, %d) i`, k, 100_000*(i+1), kind.prefix, ExpTypeFree, kind.from, kind.to, m))
		raw(kind.prefix)
		ref(kind.prefix, pgschema.RefRoleLinkFrom, "NULL::bytea", fmt.Sprintf("%d + i::bigint", 100_000*(i+1)), false)
	}
	for _, table := range []string{pgschema.TableCalcRecord, pgschema.TableRecordRef, pgschema.TableLink, pgschema.TableCalcEnd} {
		s.E.Exec(t, fmt.Sprintf(`ANALYZE "s_%d"."%s"`, k, table))
	}
	s.E.Exec(t, fmt.Sprintf(`ANALYZE %s`, PgiTable(s.Ref, pgschema.TableRawRecord)))
	return s, l
}
