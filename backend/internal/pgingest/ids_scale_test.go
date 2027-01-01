package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The decision of the identifiers of a run reads its claims by their keys and the identifiers of the KG by their index, so that its plan
// does not depend on how much memory a statement may use and what it reads goes with the claims of the run, not with the size of the KG
// (ADR-0259). Every helper, type and constant these tests add starts with ids, so that none meets a name of another test file of this folder.

// idsClaims is how many identifier claims the KG of the first test has: one object and one identifier for each, and a claim of the same
// scheme and value that stands in the references of a record.
const idsClaims = 150_000

// idsSource is a source of servers with an identifier for each (the first source of the tests).
const idsSource = `{"id":"src_ids","name":"ids","adapter":"file","datasets":[
 {"id":"ds_a","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"mac"}]}]}`

const idsMapping = `{"feeds":[
 {"id":"f_a","dataset":"ds_a","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identifiers":[{"scheme":"bmc_mac","column":"mac"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// idsSchemeName is the name the plan gives the identifier scheme of the sources of the tests.
func idsSchemeName(s *rdfSetup) string {
	for name := range s.plan.SchemeNumbers() {
		if strings.HasSuffix(name, "bmc_mac") {
			return name
		}
	}
	return "bmc_mac"
}

// idsRun is the run of the first source of a setup as one unit of the decision of the identifiers sees it.
func idsRun(s *rdfSetup, size int) *identRun {
	return &identRun{sp: s.e.st.space(s.ref.KGNo), srcNo: s.ref.SrcNo, runNo: 1,
		st: &identState{Schemes: s.plan.SchemeNumbers(), Size: size, Phase: phaseClaims, Cur2: -1, Rounds: 1, Turns: 1, Pages: 1}}
}

// idsFill gives the KG the state a run of a source that makes n servers with an identifier each leaves, and gives the computation of a run
// the same n records (as the identification of everything has them): the objects, their identifiers, the references of their records, and the
// records, the bound objects and the claims of the run. It is one statement for each table, so that n of a hundred and fifty thousand costs
// seconds and not the minutes of the runs that make the same rows.
func idsFill(t *testing.T, s *rdfSetup, n int, inRun bool) {
	t.Helper()
	k, src := s.ref.KGNo, s.ref.SrcNo
	scheme := idsSchemeName(s)
	no := s.plan.SchemeNumbers()[scheme]
	g := fmt.Sprintf("generate_series(1, %d) AS i", n)
	hash := "decode(md5('v' || i), 'hex')"
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".object (obj_no, ref, type_no, name, min_grade, seq_from) SELECT i, 'ob_' || lpad(i::text, 9, '0'), 45, 'server ' || i, 0, 1 FROM %s`, k, g))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".object_identifier (obj_no, scheme, value, scope, seq_from) SELECT i, '%s', 'mac-' || i, '', 1 FROM %s`, k, scheme, g))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state) SELECT %d, 1, 'A' || i, %d, 0, 0, NULL, i, %d FROM %s`,
		k, src+1000, pgschema.RefRoleIdentity, pgschema.RefResolved, g))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state) SELECT %d, 1, 'A' || i, %d, %d, 0, %s, i, %d FROM %s`,
		k, src+1000, pgschema.RefRoleClaim, no, hash, pgschema.RefResolved, g))
	if !inRun {
		return
	}
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_record (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) SELECT %d, 1, 'A' || i, ARRAY['A' || i], '\x00', 1, 1, 0, %d FROM %s`,
		k, src+1000, pgschema.CalcWhyUnresolved, g))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_bind (rid, feed_no, key_ord, obj_no, is_new, round_no) SELECT rid, 0, 0, rid, false, 1 FROM "s_%d".calc_record`, k, k))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO "s_%d".calc_claim (rid, scheme_no, feed_no, value_hash, value, held) SELECT i, %d, 0, %s, 'mac-' || i, false FROM %s`, k, no, hash, g))
	s.e.exec(t, fmt.Sprintf(`ANALYZE "s_%[1]d".calc_record, "s_%[1]d".calc_bind, "s_%[1]d".calc_claim, "s_%[1]d".object, "s_%[1]d".object_identifier, "s_%[1]d".record_ref`, k))
}

// idsPlanFault walks the plan of a statement (EXPLAIN, FORMAT JSON) and says what in it reads a CTE again for every row of the node that
// asks: a subplan whose plan holds a scan of a CTE.
func idsPlanFault(doc []byte) []string {
	var top []struct{ Plan map[string]any }
	if err := json.Unmarshal(doc, &top); err != nil {
		return []string{err.Error()}
	}
	var faults []string
	var holds func(node map[string]any) bool
	holds = func(node map[string]any) bool {
		if node["Node Type"] == "CTE Scan" {
			return true
		}
		kids, _ := node["Plans"].([]any)
		for _, k := range kids {
			if m, ok := k.(map[string]any); ok && holds(m) {
				return true
			}
		}
		return false
	}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		if node["Parent Relationship"] == "SubPlan" && holds(node) {
			faults = append(faults, fmt.Sprintf("a subplan (%v) that scans a CTE: %v", node["Subplan Name"], node["CTE Name"]))
		}
		kids, _ := node["Plans"].([]any)
		for _, k := range kids {
			if m, ok := k.(map[string]any); ok {
				walk(m)
			}
		}
	}
	for _, t := range top {
		walk(t.Plan)
	}
	return faults
}

// idsDecide does the units of the decision of the identifiers of the run until it is done, in one transaction with the memory a statement
// may use that is given and a time the whole of it must not pass, and says how long it took and what the plans of its statements had of
// subplans that read a CTE for every row.
func idsDecide(t *testing.T, s *rdfSetup, r *identRun, workMem string, limit time.Duration) (time.Duration, []string) {
	t.Helper()
	var faults []string
	r.seen = func(tx *sql.Tx, what, query string, args []any) {
		if what != "decide the identifiers" {
			return
		}
		var doc []byte
		if err := tx.QueryRow("EXPLAIN (COSTS OFF, FORMAT JSON) "+query, args...).Scan(&doc); err != nil {
			panic(fmt.Sprintf("%s: %v", what, err))
		}
		faults = append(faults, idsPlanFault(doc)...)
	}
	ctx, cancel := context.WithTimeout(s.e.ctx, 5*time.Minute)
	defer cancel()
	tx, err := s.e.admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, set := range []string{"SET LOCAL work_mem = '" + workMem + "'", "SET LOCAL statement_timeout = '" + strconv.Itoa(int(limit.Seconds())) + "s'"} {
		if _, err := tx.ExecContext(ctx, set); err != nil {
			t.Fatal(err)
		}
	}
	began := idnNow.Now()
	for r.st.Phase == phaseClaims {
		if err := r.claims(ctx, tx); err != nil {
			t.Fatalf("the decision of the identifiers did not end within %v with the memory %s: %v", limit, workMem, err)
		}
	}
	took := idnNow.Now().Sub(began)
	var refs int
	if err := tx.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_ref WHERE role = %d AND state = %d`, s.ref.KGNo, pgschema.RefRoleClaim, pgschema.RefResolved)).Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if want := idsClaims; refs != want {
		t.Errorf("the decision made %d references of claims that stand, not %d", refs, want)
	}
	return took, faults
}

// [REQ-1950] [REQ-1952]
func TestIdsAPageOfAHundredFiftyThousandClaimsIsDecidedByIndexProbesAndJoinsInSecondsWhateverTheMemoryOfAStatementIs(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, idsSource, idsMapping))
	began := idnNow.Now()
	idsFill(t, s, idsClaims, true)
	t.Logf("the KG of %d claims is made in %v", idsClaims, idnNow.Now().Sub(began))
	// the default memory of a statement, and the least the server allows: a plan that is the one that wins only when a table fits in memory
	// is not the plan of the second
	for _, mem := range []string{"4MB", "64kB"} {
		r := idsRun(s, 100_000) // a page of the size of a unit of the comparison: a hundred thousand and one claims
		took, faults := idsDecide(t, s, r, mem, 90*time.Second)
		t.Logf("work_mem %s: the claims of the KG are decided in %v", mem, took)
		if len(faults) > 0 {
			t.Errorf("work_mem %s: %v", mem, faults)
		}
		if took > 45*time.Second {
			t.Errorf("work_mem %s: the decision took %v", mem, took)
		}
		s.e.exec(t, fmt.Sprintf(`TRUNCATE "s_%[1]d".calc_ref, "s_%[1]d".calc_problem`, s.ref.KGNo))
	}
}

// idsOldClaimsSQL is the statement the decision had before ADR-0259, kept here so that a test holds the new one to what it decided.
func idsOldClaimsSQL(r *identRun, cond string) string {
	names := make([]string, 0, len(r.st.Schemes))
	nos := make([]string, 0, len(r.st.Schemes))
	for name, no := range r.st.Schemes {
		names = append(names, `"`+strings.ReplaceAll(name, `"`, `\"`)+`"`)
		nos = append(nos, strconv.Itoa(no))
	}
	sch := "sch AS (SELECT name, no FROM unnest('{" + strings.Join(names, ",") + "}'::text[], '{" + strings.Join(nos, ",") + "}'::int[]) AS s(name, no))"
	return "WITH " + sch + ", cl AS (SELECT c.scheme_no, c.value_hash, c.value, c.rid, c.feed_no, b.obj_no FROM {claim} c" +
		probe("x.obj_no", "{bind}", "b", "x.rid = c.rid AND x.feed_no = c.feed_no") + " WHERE NOT c.held AND " + cond + "), " +
		"cand AS (SELECT scheme_no, value_hash, value, obj_no FROM cl GROUP BY scheme_no, value_hash, value, obj_no), " +
		"hold AS (SELECT cd.scheme_no, cd.value_hash, h.obj_no FROM (SELECT DISTINCT scheme_no, value_hash, value FROM cand) cd JOIN sch ON sch.no = cd.scheme_no " +
		"JOIN {ident} h ON h.scheme = sch.name AND h.value = cd.value AND h.seq_to IS NULL " +
		"WHERE EXISTS (SELECT 1 FROM cand x WHERE x.scheme_no = cd.scheme_no AND x.value_hash = cd.value_hash AND x.obj_no = h.obj_no) " +
		"OR EXISTS (SELECT 1 FROM " + r.t(pgschema.TableRecordRef) + " x WHERE x.role = " + strconv.Itoa(int(pgschema.RefRoleClaim)) + " AND x.def_no = cd.scheme_no AND x.lookup_hash = cd.value_hash " +
		"AND x.target_no = h.obj_no AND x.state = " + strconv.Itoa(int(pgschema.RefResolved)) + " AND NOT EXISTS (SELECT 1 FROM {rec} cr WHERE cr.src_no = x.src_no AND cr.dataset_no = x.dataset_no AND cr.key = x.key))), " +
		"win AS (SELECT DISTINCT ON (scheme_no, value_hash) scheme_no, value_hash, obj_no FROM (SELECT scheme_no, value_hash, obj_no, 0 AS ord, ''::text AS oref FROM hold " +
		"UNION ALL SELECT cd.scheme_no, cd.value_hash, cd.obj_no, 1, COALESCE(o.ref, n.ref) FROM cand cd" +
		maybe("x.ref", "{obj}", "o", "x.obj_no = cd.obj_no") + maybe("x.ref", "{newobj}", "n", "x.obj_no = cd.obj_no") + ") z " +
		"ORDER BY scheme_no, value_hash, ord, oref COLLATE \"C\"), " +
		"ins AS (INSERT INTO {ref} (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT cl.rid, " + strconv.Itoa(int(pgschema.RefRoleClaim)) + ", cl.scheme_no, cl.feed_no, cl.value_hash, cl.obj_no, " +
		"CASE WHEN cl.obj_no = win.obj_no THEN " + strconv.Itoa(int(pgschema.RefResolved)) + " ELSE " + strconv.Itoa(int(pgschema.RefLostClaim)) + " END, false " +
		"FROM cl JOIN win ON win.scheme_no = cl.scheme_no AND win.value_hash = cl.value_hash RETURNING rid, sub, state) " +
		"INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT rid, " + pgschema.ProblemDefFeedSQL("sub") + ", '', '" + pgschema.ProblemIdentityConflict + "', 'an identifier of the record already names another object' FROM ins WHERE state = " + strconv.Itoa(int(pgschema.RefLostClaim))
}

// idsMixed gives the KG and the run every kind of claim the decision tells apart, n values of each kind (the object numbers are those of the
// value, so that every kind is a set of values), and says how many claims the run has:
//
//	kind 0: one object says it has the value and the KG says so (the holder is the candidate)
//	kind 1: two objects say it, the KG gives it to the larger one (the holder wins over the smaller ref)
//	kind 2: two objects say it, the KG gives it to a third that no record of the run says (a record outside the run says so: the third wins)
//	kind 3: two objects say it, the KG gives it to a third that no record says any more (nobody holds it: the smaller ref wins)
//	kind 4: two objects say it and the KG has no row (the smaller ref wins)
//	kind 5: one object says it, the KG gives it to another that no record of the run says, and the record of that one is in the run (the holder wins, the claim is lost)
//	kind 6: a held claim and one that is not (the held one is not decided)
func idsMixed(t *testing.T, s *rdfSetup, n int) int {
	t.Helper()
	k := s.ref.KGNo
	scheme := idsSchemeName(s)
	no := s.plan.SchemeNumbers()[scheme]
	src := s.ref.SrcNo + 1000
	// values v(kind, j) = kind * n + j, objects o(kind, j, m) = (kind * n + j) * 10 + m
	exec := func(q string, args ...any) { t.Helper(); s.e.exec(t, fmt.Sprintf(q, args...)) }
	vals := fmt.Sprintf("generate_series(0, %d) AS v", 7*n-1)
	kind := fmt.Sprintf("(v / %d)", n)
	hash := "decode(md5('w' || v), 'hex')"
	// the objects: three for every value
	exec(`INSERT INTO "s_%d".object (obj_no, ref, type_no, name, min_grade, seq_from) SELECT v * 10 + m, 'ob_' || lpad((v * 10 + m)::text, 9, '0'), 45, 'o', 0, 1 FROM %s CROSS JOIN generate_series(1, 3) AS m`, k, vals)
	// the claims of the run: the objects 1 and 2 of a value (the second only for the kinds that have two), each by its own record
	exec(`INSERT INTO "s_%d".calc_record (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) SELECT %d, 1, 'r' || (v * 10 + m), ARRAY['x'], '\x00', 1, 1, 0, %d FROM %s CROSS JOIN generate_series(1, 2) AS m WHERE m = 1 OR %s IN (1, 2, 3, 4)`,
		k, src, pgschema.CalcWhyUnresolved, vals, kind)
	exec(`INSERT INTO "s_%[1]d".calc_bind (rid, feed_no, key_ord, obj_no, is_new, round_no) SELECT c.rid, 0, 0, substr(c.key, 2)::bigint, false, 1 FROM "s_%[1]d".calc_record c`, k)
	exec(`INSERT INTO "s_%[1]d".calc_claim (rid, scheme_no, feed_no, value_hash, value, held) SELECT c.rid, %[2]d, 0, decode(md5('w' || (substr(c.key, 2)::bigint / 10)), 'hex'), 'val-' || (substr(c.key, 2)::bigint / 10), false FROM "s_%[1]d".calc_record c`, k, no)
	exec(`INSERT INTO "s_%[1]d".calc_claim (rid, scheme_no, feed_no, value_hash, value, held) SELECT c.rid, %[2]d, 0, decode(md5('h' || (substr(c.key, 2)::bigint / 10)), 'hex'), 'held-' || (substr(c.key, 2)::bigint / 10), true FROM "s_%[1]d".calc_record c WHERE substr(c.key, 2)::bigint / 10 / %[3]d = 6`, k, no, n)
	// what the KG says: who holds the value now
	holder := fmt.Sprintf("CASE %s WHEN 0 THEN v * 10 + 1 WHEN 1 THEN v * 10 + 2 WHEN 2 THEN v * 10 + 3 WHEN 3 THEN v * 10 + 3 WHEN 5 THEN v * 10 + 3 END", kind)
	exec(`INSERT INTO "s_%d".object_identifier (obj_no, scheme, value, scope, seq_from) SELECT %s, '%s', 'val-' || v, '', 1 FROM %s WHERE %s IN (0, 1, 2, 3, 5)`, k, holder, scheme, vals, kind)
	// a record outside the run says the holder has it: for the kinds 2 and 5 (the holder's record), not for 3 (its record says another value now)
	exec(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state) SELECT %d, 2, 'q' || v, %d, %d, 0, %s, v * 10 + 3, %d FROM %s WHERE %s IN (2, 5)`,
		k, src, pgschema.RefRoleClaim, no, hash, pgschema.RefResolved, vals, kind)
	exec(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state) SELECT %d, 2, 'q' || v, %d, %d, 0, %s, v * 10 + 3, %d FROM %s WHERE %s = 3`,
		k, src, pgschema.RefRoleClaim, no, "decode(md5('other' || v), 'hex')", pgschema.RefResolved, vals, kind)
	// the holder of the kind 1 is the claimant of the run: its record is in the run, so the record of the KG that says the same is not outside it
	exec(`INSERT INTO "s_%d".record_ref (src_no, dataset_no, key, role, def_no, sub, lookup_hash, target_no, state) SELECT %d, 1, 'r' || (v * 10 + 2), %d, %d, 0, %s, v * 10 + 2, %d FROM %s WHERE %s = 1`,
		k, src, pgschema.RefRoleClaim, no, hash, pgschema.RefResolved, vals, kind)
	exec(`ANALYZE "s_%[1]d".calc_record, "s_%[1]d".calc_bind, "s_%[1]d".calc_claim, "s_%[1]d".object, "s_%[1]d".object_identifier, "s_%[1]d".record_ref`, k)
	return s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_claim WHERE NOT held`, k))
}

// idsOutcome is what a decision wrote: the references of the claims, by the record, and the problems it told.
func idsOutcome(t *testing.T, s *rdfSetup) string {
	t.Helper()
	k := s.ref.KGNo
	return s.e.text(t, fmt.Sprintf(`SELECT (SELECT count(*) || ':' || md5(coalesce(string_agg(r.rid || '/' || r.def_no || '/' || r.sub || '/' || r.target_no || '/' || r.state, ' ' ORDER BY r.rid, r.def_no, r.sub), ''))
		FROM "s_%[1]d".calc_ref r) || ' ' || (SELECT count(*) || ':' || md5(coalesce(string_agg(p.rid || '/' || p.kind, ' ' ORDER BY p.rid), '')) FROM "s_%[1]d".calc_problem p)`, k))
}

// [REQ-1952] [REQ-1951]
func TestIdsTheNewDecisionOfTheIdentifiersIsTheOldOneOnEveryKindOfClaim(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, idsSource, idsMapping))
	claims := idsMixed(t, s, 400)
	r := idsRun(s, 1_000_000)
	cond := "(c.scheme_no, c.value_hash) > ($1, decode($2, 'hex'))"
	ctx := s.e.ctx
	conn, err := s.e.admin.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	run := func(workMem, query string) {
		t.Helper()
		for _, set := range []string{"SET enable_nestloop = off", "SET work_mem = '" + workMem + "'"} {
			if _, err := conn.ExecContext(ctx, set); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := conn.ExecContext(ctx, query, -1, ""); err != nil {
			t.Fatal(err)
		}
	}
	// the old statement is held to work with the memory it needed to be quick
	run("256MB", r.q(idsOldClaimsSQL(r, cond)))
	old := idsOutcome(t, s)
	lost := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_ref WHERE state = %d`, s.ref.KGNo, pgschema.RefLostClaim))
	s.e.exec(t, fmt.Sprintf(`TRUNCATE "s_%[1]d".calc_ref, "s_%[1]d".calc_problem`, s.ref.KGNo))
	run("64kB", r.q(r.claimsSQL(cond)))
	if got := idsOutcome(t, s); got != old {
		t.Errorf("the new decision is not the old one:\nold %s\nnew %s", old, got)
	}
	if lost == 0 || lost == claims {
		t.Errorf("the decision lost %d of %d claims: the kinds of the test do not tell the decision apart", lost, claims)
	}
}

// The second source of the tests of what a run of a new source identifies: it makes chassis (a type the first source has none of) that it
// finds by the manufacturer and the serial.
const idsSourceOther = `{"id":"src_ids_o","name":"ids o","adapter":"file","datasets":[
 {"id":"ds_o","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"}]}]}`

const idsMappingOther = `{"feeds":[
 {"id":"f_o","dataset":"ds_o","object_type":"Chassis","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// The other kind of second source says things about the servers of the first: one that is the same server by its serial and its identifier, one
// that is a new server whose identifier is a server's that the first source has (the claim is lost), and one that is new.
const idsSourceSame = `{"id":"src_ids_s","name":"ids s","adapter":"file","datasets":[
 {"id":"ds_s","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"mac"}]}]}`

const idsMappingSame = `{"feeds":[
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identifiers":[{"scheme":"bmc_mac","column":"mac"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}]}`

// idsFirstRows are the rows of the first source: n servers.
func idsFirstRows(n int) pgiTexts {
	var b strings.Builder
	b.WriteString("asset_id,serial,manufacturer,mac\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "A%d,sn%d,Zorvane,mac%d\n", i, i, i)
	}
	return pgiTexts{"ds_a": b.String()}
}

// idsSecond is a run of a second source put to a KG whose first source applied n servers: the report of the run, and the state of the KG
// after it.
type idsSecond struct {
	b       *rdfSetup
	everyth string // the records the identification of everything added to the run
	full    string // whether the identification was of everything
	lost    string // the claims the run lost
	content string
	objects string
	marks   string // the marks of the second source after the run
	// computed is the objects the report of the run says it computed, and problems the records the KG has a problem of (the KG's own table, which
	// the report of a run is not): the first is what the run looked at, the second is the KG as a whole (ADR-0259).
	computed int
	problems int
}

// idsPutSecond makes the KG of the first source (n servers), puts the second source to it and runs it once with the rows given. everything
// forces the run to compute everything, as a restore or a discard would.
func idsPutSecond(t *testing.T, n int, source, mapping string, rows pgiTexts, everything bool) idsSecond {
	t.Helper()
	planA, planB := pgiPlan(t, idsSource, idsMapping), pgiPlan(t, source, mapping)
	a := rdfNew(t, planA)
	va := flwServerOf(a, t, "server-a", map[int64]*ingest.Plan{a.ref.SrcNo: planA})
	if _, res := grdGo(va, t, idsFirstRows(n), grdAt(0), nil); res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the first source came out as %+v", res.End)
	}
	b := &rdfSetup{e: a.e, kg: a.kg, plan: planB, ref: a.e.attach(t, a.kg, planB)}
	vb := flwServerOf(b, t, "server-b", map[int64]*ingest.Plan{a.ref.SrcNo: planA, b.ref.SrcNo: planB})
	if everything {
		b.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, b.ref.SrcNo)
	}
	l, res := grdGo(vb, t, rows, grdAt(1), nil)
	if res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the second source came out as %+v", res.End)
	}
	return idsSecond{b: b, everyth: grdCounts(b, t, l.No, "identify,counts,everything"), full: grdCounts(b, t, l.No, "identify,full"), lost: grdCounts(b, t, l.No, "identify,counts,lost_claims"),
		content: grdContent(b, t), objects: prkObjects(b, t), marks: grdMarks(b, t), computed: res.Report.Recompute.Objects,
		problems: b.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".record_problem`, b.ref.KGNo))}
}

// [REQ-1953] [REQ-1954] [REQ-1957]
func TestIdsAFirstRunOfASourcePutToAKGThatHasDataIdentifiesOnlyItsOwnRecordsAndLeavesTheKGAsTheIdentificationOfEverythingDoes(t *testing.T) {
	const servers = 120
	cases := []struct {
		name, source, mapping string
		rows                  pgiTexts
	}{
		{"a type the first source has none of", idsSourceOther, idsMappingOther, pgiTexts{"ds_o": "asset_id,serial,manufacturer\nC1,c1,Zorvane\nC2,c2,Zorvane\n"}},
		{"servers the first source has, and a claim it loses", idsSourceSame, idsMappingSame, pgiTexts{"ds_s": "asset_id,serial,manufacturer,mac\n" +
			"B5,sn5,Zorvane,mac5\nB7,sn9001,Zorvane,mac7\nB9,sn9002,Zorvane,mac9002\n"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			own := idsPutSecond(t, servers, c.source, c.mapping, c.rows, false)
			all := idsPutSecond(t, servers, c.source, c.mapping, c.rows, true)
			// the run of the new source reads the records it brought; the run that computes everything reads the servers of the first source too
			if own.full != "" || own.everyth != "" && own.everyth != "0" {
				t.Errorf("the first run of a source put to a KG that has data computed everything (%q) and added %q records", own.full, own.everyth)
			}
			if all.full != "true" || all.everyth == "" || all.everyth == "0" {
				t.Fatalf("the run that is told to compute everything computed it %q and added %q records", all.full, all.everyth)
			}
			if own.content != all.content || own.objects != all.objects || own.lost != all.lost {
				t.Errorf("the KG after the run of the new source is not what the identification of everything makes:\n%s\n%s lost %s\n---\n%s\n%s lost %s", own.content, own.objects, own.lost, all.content, all.objects, all.lost)
			}
			// the report counts what the run looked at again, so that a run that did not compute everything reports fewer objects than the one that did;
			// what the KG has (its objects, links, identifiers, the problems of its records) is the same
			if own.computed >= all.computed || own.computed == 0 {
				t.Errorf("the report of the run that computed its own records says %d objects, and the one that computed everything %d", own.computed, all.computed)
			}
			if own.problems != all.problems {
				t.Errorf("the KG has %d record problems after the run of the new source, and %d after the run that computed everything", own.problems, all.problems)
			}
			if own.marks != "false false" {
				t.Errorf("the marks of the new source after its first run are %s", own.marks)
			}
		})
	}
}

// [REQ-1953] [REQ-1954]
func TestIdsASourcePutToAKGMarksTheKGToBeComputedWholeOnlyWhenNoSourceOfTheKGHasAppliedAnything(t *testing.T) {
	planA, planB := pgiPlan(t, idsSource, idsMapping), pgiPlan(t, idsSourceOther, idsMappingOther)
	a := rdfNew(t, planA)
	if got := grdMarks(a, t); got != "true true" {
		t.Errorf("the first source of a KG has the marks %s", got)
	}
	// a second source put to a KG whose sources have applied nothing is still the first of the KG's runs: the mark stays, and the first run puts both out
	early := &rdfSetup{e: a.e, kg: a.kg, plan: planB, ref: a.e.attach(t, a.kg, planB)}
	if got := grdMarks(early, t); got != "true true" {
		t.Errorf("a source put to a KG that has no data has the marks %s", got)
	}
	va := flwServerOf(a, t, "server-a", map[int64]*ingest.Plan{a.ref.SrcNo: planA, early.ref.SrcNo: planB})
	if _, res := grdGo(va, t, idsFirstRows(3), grdAt(0), nil); res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the first source came out as %+v", res.End)
	}
	// a source put to a KG that has data is received whole and does not mark the KG
	planC := pgiPlan(t, strings.ReplaceAll(idsSourceOther, "src_ids_o", "src_ids_c"), idsMappingOther)
	late := &rdfSetup{e: a.e, kg: a.kg, plan: planC, ref: a.e.attach(t, a.kg, planC)}
	if got := grdMarks(late, t); got != "true false" {
		t.Errorf("a source put to a KG that has data has the marks %s", got)
	}
	// attaching it again does not change what it has
	a.e.attach(t, a.kg, planC)
	if got := grdMarks(late, t); got != "true false" {
		t.Errorf("a source put to the KG again has the marks %s", got)
	}
}

// [REQ-1955]
func TestIdsATrialOfASourceTheKGDoesNotHaveComputesEverythingOnlyWhenTheKGHasNoData(t *testing.T) {
	planB := pgiPlan(t, rclSourceB, rclMappingBOwn)
	texts := rclTextsB([]string{"RZ,RK9"}, []string{"M9,Zorvane,sn9,RK9,7"})
	trial := func(s *rdfSetup) ingest.SourceMarks {
		t.Helper()
		ts, ref := trsOpen(t, s, planB)
		v := flwServerOf(s, t, "trial", map[int64]*ingest.Plan{s.ref.SrcNo: s.plan, ref.SrcNo: planB})
		_, lease := trsFlow(t, s, v, ts, planB, texts)
		st, err := ts.RunState(s.e.ctx, lease.No)
		if err != nil {
			t.Fatal(err)
		}
		return st.Marks
	}
	withData, _ := flwBefore(t)
	if m := trial(withData); m.FullCompute || !m.First || !m.FullReceive {
		t.Errorf("the trial of a source a KG that has data does not have read the marks %+v", m)
	}
	empty := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	if m := trial(empty); !m.FullCompute || !m.First {
		t.Errorf("the trial of a source a KG that has no data does not have read the marks %+v", m)
	}
}
