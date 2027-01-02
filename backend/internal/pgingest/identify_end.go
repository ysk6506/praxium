package pgingest

import (
	"context"
	"database/sql"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The last phases of the identification: the records that only find an object, the identifiers the objects are said to have, and the
// references and the objects of the run.

// lookup binds the records of a range whose feed does not make objects, or whose row a rule filters out, to the objects there are
// (an object of the index, or one this run made): they keep an object alive and make none (ingestion-at-scale-identity.md 2.2, rule 6).
func (r *identRun) lookup(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Cur >= st.MaxRid {
		st.Phase, st.Cur, st.CurKey, st.Cur2 = phaseClaims, 0, "", -1
		return nil
	}
	hi := st.Cur + int64(st.Size)
	none := strconv.Itoa(int(roleIdentity))
	query := "WITH {feeds}, ks AS (SELECT k.rid, k.feed_no, k.key_ord, k.type_no, " + sigSQL() + " AS sig_hash, k.held, f.creates, " + ctxSQL + " AS c FROM {key} k" +
		probe("x.src_no", "{rec}", "rc", "x.rid = k.rid") + " JOIN feeds f ON f.src_no = rc.src_no AND f.feed_no = k.feed_no" + chainSQL(r.branches()) +
		absent("{bind}", "hb", "x.rid = k.rid AND x.feed_no = k.feed_no") + absent("{ref}", "hr", "x.rid = k.rid AND x.def_no = k.feed_no AND x.role = "+none) +
		" WHERE k.rid > $1 AND k.rid <= $2 AND (NOT f.creates OR k.held) AND hb.hit IS NULL AND hr.hit IS NULL), " +
		"fk AS (SELECT ks.*, CASE WHEN ks.c IS NOT NULL THEN " + lookupSQL("ks.type_no", "ks.c", "ks.sig_hash") + " END AS found FROM ks), " +
		"b AS (SELECT DISTINCT ON (rid, feed_no) rid, feed_no, key_ord, found FROM fk WHERE found IS NOT NULL ORDER BY rid, feed_no, key_ord), " +
		"ib AS (INSERT INTO {bind} (rid, feed_no, key_ord, obj_no, is_new, round_no) SELECT rid, feed_no, key_ord, found, false, 0 FROM b RETURNING 1), " +
		"nb AS (SELECT rid, feed_no, bool_or(held) AS held, bool_or(creates) AS creates FROM fk GROUP BY rid, feed_no HAVING bool_or(found IS NOT NULL) = false), " +
		"ir AS (INSERT INTO {ref} (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT rid, " + none + ", feed_no, 0, NULL, NULL, " +
		"CASE WHEN held THEN " + strconv.Itoa(int(pgschema.RefHeld)) + " ELSE " + strconv.Itoa(int(pgschema.RefUnresolved)) + " END, false FROM nb RETURNING 1), " +
		"ip AS (INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT rid, " + pgschema.ProblemDefFeedSQL("feed_no") + ", '', '" + pgschema.ProblemOrphanValue + "', 'no object of the type has this identity' FROM nb WHERE NOT held AND NOT creates RETURNING 1) " +
		"SELECT count(*) FROM ir"
	if _, err := r.scanInt(ctx, tx, "find the objects of the records that make none", r.q(query), st.Cur, hi); err != nil {
		return err
	}
	st.Cur = hi
	return nil
}

// claims decides, for a range of the identifiers (scheme and value) that the records say objects have, which object has each: the one
// that has it already and still says so, else the one whose id is the smallest. The others lose, and say so.
func (r *identRun) claims(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	var no sql.NullInt64
	var hash sql.NullString
	endQuery := r.q("SELECT scheme_no, encode(value_hash, 'hex') FROM {claim} WHERE (scheme_no, value_hash) > ($1, decode($2, 'hex')) " +
		"ORDER BY scheme_no, value_hash OFFSET $3 LIMIT 1")
	r.saw(tx, "claims end", endQuery, st.Cur2, st.CurKey, st.Size)
	err := tx.QueryRowContext(ctx, endQuery, st.Cur2, st.CurKey, st.Size).Scan(&no, &hash)
	last := isNoRows(err)
	if err != nil && !last {
		return dbErr(err, "find the end of the unit")
	}
	cond := "(c.scheme_no, c.value_hash) > ($1, decode($2, 'hex'))"
	args := []any{st.Cur2, st.CurKey}
	if !last {
		cond += " AND (c.scheme_no, c.value_hash) <= ($3, decode($4, 'hex'))"
		args = append(args, no.Int64, hash.String)
	}
	// The statement joins the claims of the page with the winners of their identifiers: two sets whose sizes the planner cannot tell (the page
	// is a range of a row of columns, the winners a DISTINCT ON), so that it sometimes plans a nested loop, which reads the winners again for
	// every claim. At a hundred thousand claims that took minutes (200 thousand objects, ADR-0180); a hash or merge join reads each once.
	if _, err := tx.ExecContext(ctx, "SET LOCAL enable_nestloop = off"); err != nil {
		return dbErr(err, "plan the decision of the identifiers")
	}
	lost, err := r.exec(ctx, tx, "decide the identifiers", r.q(r.claimsSQL(cond)), args...)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL enable_nestloop = on"); err != nil {
		return dbErr(err, "plan the statements after the decision of the identifiers")
	}
	st.Counts.Lost += lost
	if last {
		st.Phase, st.Cur = phaseFinish, 0
		return nil
	}
	st.Cur2, st.CurKey = no.Int64, hash.String
	return nil
}

func (r *identRun) claimsSQL(cond string) string {
	names := make([]string, 0, len(r.st.Schemes))
	for name := range r.st.Schemes {
		names = append(names, name)
	}
	sort.Strings(names)
	var nos []string
	for i, name := range names {
		nos = append(nos, strconv.Itoa(r.st.Schemes[name]))
		names[i] = `"` + strings.ReplaceAll(name, `"`, `\"`) + `"`
	}
	sch := "sch AS (SELECT name, no FROM unnest('{" + strings.Join(names, ",") + "}'::text[], '{" + strings.Join(nos, ",") + "}'::int[]) AS s(name, no))"
	claim, resolved := strconv.Itoa(int(pgschema.RefRoleClaim)), strconv.Itoa(int(pgschema.RefResolved))
	lost := strconv.Itoa(int(pgschema.RefLostClaim))
	notes, unnoted := r.unclaimedSQL()
	return "WITH " + sch + ", cl AS (SELECT c.scheme_no, c.value_hash, c.value, c.rid, c.feed_no, b.obj_no, " + unnoted + " AS nobody FROM {claim} c" +
		probe("x.obj_no", "{bind}", "b", "x.rid = c.rid AND x.feed_no = c.feed_no") + notes + " WHERE NOT c.held AND c.scheme_no > 0 AND " + cond + "), " +
		// a claim that is noted (identify_unclaimed.go) gets no object: it is lost, as a claim of a value that names another object is
		"cand AS (SELECT scheme_no, value_hash, value, obj_no FROM cl WHERE NOT nobody GROUP BY scheme_no, value_hash, value, obj_no), " +
		// the objects that have each value now: the open rows of the identifiers, found by the index of the scheme and the value, once for each value
		"dh AS (SELECT cd.scheme_no, cd.value_hash, h.obj_no FROM (SELECT DISTINCT scheme_no, value_hash, value FROM cand) cd JOIN sch ON sch.no = cd.scheme_no" +
		scan("x.obj_no", "{ident}", "h", "x.scheme = sch.name AND x.value = cd.value AND x.seq_to IS NULL") + "), " +
		// an object that has the value keeps it when one of the records of the run says it has it (the first branch), or a record the run does not read
		// says so (the second, found by the index of the references of claims, and not one of the records of the run, found by its key): two branches that
		// are joined to what they are asked of, not one condition of two subqueries, which is the plan that asks the whole of a set again for each row
		"hold AS (SELECT dh.scheme_no, dh.value_hash, dh.obj_no FROM dh WHERE EXISTS (SELECT 1 FROM cand x WHERE x.scheme_no = dh.scheme_no AND x.value_hash = dh.value_hash AND x.obj_no = dh.obj_no) " +
		"UNION SELECT dh.scheme_no, dh.value_hash, dh.obj_no FROM dh CROSS JOIN LATERAL (SELECT 1 AS hit FROM " + r.t(pgschema.TableRecordRef) + " x" +
		absentRec("x", "cr") +
		" WHERE x.role = " + claim + " AND x.def_no = dh.scheme_no AND x.lookup_hash = dh.value_hash AND x.target_no = dh.obj_no AND x.state = " + resolved + " AND cr.hit IS NULL LIMIT 1) z), " +
		"win AS (SELECT DISTINCT ON (scheme_no, value_hash) scheme_no, value_hash, obj_no FROM (SELECT scheme_no, value_hash, obj_no, 0 AS ord, ''::text AS oref FROM hold " +
		"UNION ALL SELECT cd.scheme_no, cd.value_hash, cd.obj_no, 1, COALESCE(o.ref, n.ref) FROM cand cd" +
		maybe("x.ref", "{obj}", "o", "x.obj_no = cd.obj_no") + maybe("x.ref", "{newobj}", "n", "x.obj_no = cd.obj_no") + ") z " +
		"ORDER BY scheme_no, value_hash, ord, oref COLLATE \"C\"), " +
		"ins AS (INSERT INTO {ref} (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT cl.rid, " + claim + ", cl.scheme_no, cl.feed_no, cl.value_hash, cl.obj_no, " +
		"CASE WHEN NOT cl.nobody AND cl.obj_no = win.obj_no THEN " + resolved + " ELSE " + lost + " END, false " +
		"FROM cl LEFT JOIN win ON win.scheme_no = cl.scheme_no AND win.value_hash = cl.value_hash RETURNING rid, sub, state, def_no, lookup_hash) " +
		"INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT ins.rid, " + pgschema.ProblemDefFeedSQL("ins.sub") + ", '', '" + pgschema.ProblemIdentityConflict + "', " +
		"CASE WHEN w.scheme_no IS NULL THEN 'an identifier of the record is the identifier of no object' ELSE 'an identifier of the record already names another object' END " +
		"FROM ins LEFT JOIN win w ON w.scheme_no = ins.def_no AND w.value_hash = ins.lookup_hash WHERE ins.state = " + lost
}

// absentRec is a join that says, with one probe of the index of the records of the run, whether the record of the row alias (a row of the references)
// is one the run reads: the alias given to the join has the column hit, NULL when it is not. A record that takes part with the copy of its keys claims
// nothing in the run, so what it said before stands.
func absentRec(row, alias string) string {
	return " LEFT JOIN LATERAL (SELECT 1 AS hit FROM {rec} y WHERE y.src_no = " + row + ".src_no AND y.dataset_no = " + row + ".dataset_no AND y.key = " + row + ".key AND " + keptOut("y") + " LIMIT 1) " + alias + " ON true"
}

// finish ends the identification, a range of the records at a time: the records that no key could bind are references that are not
// solved, the records that are bound are references that are, and the objects they are bound to are the objects of the run. What it
// does adds up what the identification made, for the report.
func (r *identRun) finish(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if st.Cur >= st.MaxRid {
		st.Phase = phaseDone
		return nil
	}
	hi := st.Cur + int64(st.Size)
	id := strconv.Itoa(int(roleIdentity))
	steps := []unitStep{
		{"end the identification", "WITH {feeds}, p AS (SELECT k.rid, k.feed_no, rc.src_no, bool_or(k.anc_types IS NOT NULL) AS ctx FROM {key} k" + probe("x.src_no", "{rec}", "rc", "x.rid = k.rid") +
			" JOIN feeds f ON f.src_no = rc.src_no AND f.feed_no = k.feed_no AND f.creates" +
			absent("{bind}", "hb", "x.rid = k.rid AND x.feed_no = k.feed_no") + absent("{ref}", "hr", "x.rid = k.rid AND x.def_no = k.feed_no AND x.role = "+id) +
			" WHERE NOT k.held AND k.rid > $1 AND k.rid <= $2 AND hb.hit IS NULL AND hr.hit IS NULL GROUP BY k.rid, k.feed_no, rc.src_no), " +
			"r AS (" + refUnresolved("p") + " RETURNING 1) INSERT INTO {prob} (rid, def_no, field, kind, reason) SELECT p.rid, " + pgschema.ProblemDefFeedSQL("p.feed_no") + ", '', " +
			"CASE WHEN p.ctx THEN '" + pgschema.ProblemContextParent + "' ELSE '" + pgschema.ProblemIdentityConflict + "' END, " +
			"CASE WHEN p.ctx THEN 'the parent of this record is not found, so its key cannot be told' || COALESCE(': ' || nm.miss, '') ELSE 'no key of this record could be bound to an object' END " +
			"FROM p" + missingParents(r.branches()),
			nil, false},
		// the reference of a record to its object is retirable when the feed of the record may retire what it makes (the judge of what
		// may be retired reads it: expand_retire.go). A record a merge brought to the object says nothing of that: the object it goes back to by a split is the one its feed
		// made, and the object it leaves stays when its own feeds keep it (ADR-0266 decision 8)
		// a record that is of no group (every key it gives is nobody's, or no object was told for it) keeps what it was under before a merge while it gives a key it gave
		{what: "keep what the records of no group were under", query: "INSERT INTO {mem} (rid, feed_no, before_no) SELECT DISTINCT p.rid, p.feed_no, p.before_no FROM " +
			"(SELECT x.rid, x.src_no, x.dataset_no, x.key FROM {rec} x WHERE x.rid > $1 AND x.rid <= $2) r CROSS JOIN LATERAL (SELECT r.rid, z.feed_no, z.before_no FROM {rkey} z " +
			"WHERE z.src_no = r.src_no AND z.dataset_no = r.dataset_no AND z.key = r.key AND z.before_no IS NOT NULL OFFSET 0) p " +
			"WHERE (SELECT true FROM {gmem} g WHERE g.rid = p.rid AND g.feed_no = p.feed_no LIMIT 1) IS NULL AND " + keptKeySQL + " ON CONFLICT DO NOTHING"},
		{"end the identification", "WITH {feeds} INSERT INTO {ref} (rid, role, def_no, sub, lookup_hash, target_no, state, retirable) SELECT b.rid, " + id + ", b.feed_no, 0, NULL, b.obj_no, " +
			strconv.Itoa(int(pgschema.RefResolved)) + ", COALESCE(f.retires, false) AND (SELECT true FROM {mem} mm WHERE mm.rid = b.rid AND mm.feed_no = b.feed_no AND mm.before_no <> b.obj_no LIMIT 1) IS NULL" +
			// an object this run makes, or brings back after it was closed, is the one of the feed whatever the record remembers of a merge before
			" OR COALESCE(f.retires, false) AND ((SELECT true FROM {newobj} n WHERE n.obj_no = b.obj_no LIMIT 1) IS NOT NULL" +
			" OR (SELECT true FROM {obj} o WHERE o.obj_no = b.obj_no AND o.retired_seq IS NOT NULL LIMIT 1) IS NOT NULL) FROM {bind} b" + probe("x.src_no", "{rec}", "rc", "x.rid = b.rid") +
			" LEFT JOIN feeds f ON f.src_no = rc.src_no AND f.feed_no = b.feed_no WHERE b.rid > $1 AND b.rid <= $2", []*int{&st.Counts.Bound}, false},
		{"end the identification", "INSERT INTO {objrun} (obj_no, why) SELECT DISTINCT obj_no, " + strconv.Itoa(int(pgschema.ObjectWhyIdentified)) +
			" FROM {bind} WHERE rid > $1 AND rid <= $2 ON CONFLICT DO NOTHING", nil, false},
	}
	for _, s := range steps {
		s.query = strings.ReplaceAll(s.query, "{objrun}", r.t(pgschema.TableCalcObject))
		if err := r.run(ctx, tx, s, st.Cur, hi); err != nil {
			return err
		}
	}
	// the records left unresolved are counted here, once, from the references of the range as they stand when the identification ends (ADR-0264): a record that a round left
	// and a later round bound, or that two steps left, is not counted twice, and the records of other sources that the run read again and that stay unresolved are not the
	// records of this run's source (their problems are counted apart, as the problems of other sources)
	left, err := r.scanInt(ctx, tx, "count the records left unresolved", r.q("SELECT count(*) FROM {ref} x JOIN {rec} rc ON rc.rid = x.rid WHERE x.rid > $1 AND x.rid <= $2 AND x.role = "+id+
		" AND x.state = "+strconv.Itoa(int(pgschema.RefUnresolved))+" AND rc.src_no = "+strconv.FormatInt(r.srcNo, 10)), st.Cur, hi)
	if err != nil {
		return err
	}
	st.Counts.Unresolved += int(left)
	st.Cur = hi
	return nil
}

// missingParents is the join (nm, after the row p of a record that was not bound) that says, for a record that has a key with contexts, which of the parents of the contexts
// were not found: the link type, the type and the name of the key of the parent, as the mapping names them (the label of the CTE kc) and never a value of the record. The
// parents are looked for for the records that are not bound only, so a run in which every record is bound makes no such search (ADR-0263). It is read once for each row of p,
// by the index of the keys: as a second table joined to p, the database could read all of it again for each row, which did not end for a hundred thousand records that wait.
func missingParents(branches int) string {
	return " LEFT JOIN LATERAL (SELECT string_agg(DISTINCT m.label, ', ' ORDER BY m.label) AS miss FROM " +
		"(SELECT x.key_ord, x.anc_types, x.anc_sigs FROM {key} x WHERE p.ctx AND x.rid = p.rid AND x.feed_no = p.feed_no AND x.anc_types IS NOT NULL OFFSET 0) k" + chainSQL(branches) +
		" CROSS JOIN LATERAL (VALUES (1, " + parentSQL(1) + "), (2, " + parentSQL(2) + "), (3, " + parentSQL(3) + ")) v(br, o)" +
		" JOIN kc m ON m.src_no = p.src_no AND m.feed_no = p.feed_no AND m.key_ord = k.key_ord AND m.branch = v.br WHERE v.o IS NULL) nm ON true"
}
