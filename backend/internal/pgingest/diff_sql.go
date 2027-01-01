package pgingest

import (
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The statements of the difference (ADR-0127). A statement of the rows phase reads a range of one source by its key ($1 < key <= $2) and,
// for each row of it, what the KG has by an index, one row at a time (a scalar subquery or a lateral one with OFFSET 0, as the isolation
// does: a join could be turned into one that reads a whole table of the KG). What differs is written to calc_diffrow with the kind, the type
// and the change of each row given back, which the unit counts. {T} is the table of the type $3.

// diffExtentSQL is how many of the next $2 rows of a source after the number $1 there are, and the number of the last: col is the number,
// from the table and cond what else a row of the source is.
func diffExtentSQL(col, from, cond string) string {
	return "SELECT count(*), COALESCE(max(x), 0) FROM (SELECT " + col + " AS x FROM " + from + " WHERE " + cond + col + " > $1 ORDER BY " + col + " LIMIT $2) z"
}

// diffReturning is what a statement that writes rows of the difference gives back.
const diffReturning = " RETURNING kind, type_no, change_kind"

// The objects the run staged: the types of a range, and the rows of a type that are new or whose content is not the one the KG has open.
const (
	diffStagedTypesSQL = "SELECT DISTINCT type_no FROM {stobj} WHERE obj_no > $1 AND obj_no <= $2 ORDER BY type_no"
	diffObjectsSQL     = "INSERT INTO {drow} (kind, type_no, ref, entity_no, change_kind, old_hash, new_hash) " +
		"SELECT {KO}, $3, d.ref, d.obj_no, CASE WHEN d.old IS NULL THEN {CA} ELSE {CC} END, d.old, d.content_hash FROM (" +
		"SELECT so.obj_no, so.ref, so.content_hash, (SELECT t.content_hash FROM {T} t WHERE t.obj_no = so.obj_no) AS old, " +
		// an object that records move into or out of changes when the records it stands on do, though every value stays
		"CASE WHEN so.obj_no IN (SELECT m.obj_no FROM {move} m UNION SELECT m.to_no FROM {move} m) THEN (SELECT t.source_refs <> so.source_refs FROM {T} t WHERE t.obj_no = so.obj_no) END AS refs " +
		"FROM {stobj} so WHERE so.obj_no > $1 AND so.obj_no <= $2 AND so.type_no = $3) d WHERE d.old IS NULL OR d.old <> d.content_hash OR d.refs" + diffReturning
)

// diffIdentsSQL is the identifiers of the objects of a range the run staged: one the staged identifiers have and the KG has not open is
// added, one the KG has open and the staged identifiers have not is retired. A row names the identifier by its hash (IdentRowHash), which is
// the tie of the rows of one object too. The identifiers of an object the run leaves stay as they are, and the ones of an object it retires are closed (diffRetireIdentsSQL).
var diffIdentsSQL = "WITH o AS (SELECT obj_no, ref, type_no FROM {stobj} WHERE obj_no > $1 AND obj_no <= $2), " +
	"n AS (SELECT o.obj_no, o.ref, o.type_no, s.scheme, s.value, s.scope FROM o CROSS JOIN LATERAL (SELECT s.scheme, s.value, s.scope FROM {stid} s WHERE s.obj_no = o.obj_no OFFSET 0) s), " +
	"k AS (SELECT o.obj_no, o.ref, o.type_no, i.scheme, i.value, i.scope FROM o CROSS JOIN LATERAL (SELECT i.scheme, i.value, i.scope FROM {ident} i WHERE i.obj_no = o.obj_no AND i.seq_to IS NULL OFFSET 0) i), " +
	"c AS (SELECT a.*, {CA} AS ch FROM (SELECT * FROM n EXCEPT SELECT * FROM k) a UNION ALL SELECT b.*, {CR} FROM (SELECT * FROM k EXCEPT SELECT * FROM n) b), " +
	"h AS (SELECT c.*, " + pgschema.IdentRowHashExpr("c") + " AS h FROM c) " +
	"INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, old_hash, new_hash) " +
	"SELECT {KI}, type_no, ref, h, obj_no, ch, CASE WHEN ch = {CR} THEN h END, CASE WHEN ch = {CA} THEN h END FROM h" + diffReturning

// The objects the run retires (calc_object.why 4, and not staged: isoRetiring of the isolation): the types of a range, and the rows of a
// type that the KG has open.
var (
	diffRetireTypesSQL = "SELECT DISTINCT (SELECT o.type_no FROM {obj} o WHERE o.obj_no = c.obj_no) FROM {objrun} c WHERE c.why = {RETIRE} AND c.obj_no > $1 AND c.obj_no <= $2"
	diffRetireSQL      = "INSERT INTO {drow} (kind, type_no, ref, entity_no, change_kind, old_hash) " +
		"SELECT {KO}, $3, t.ref, t.obj_no, {CR}, t.content_hash FROM {objrun} c CROSS JOIN LATERAL (SELECT t.obj_no, t.ref, t.content_hash FROM {T} t WHERE t.obj_no = c.obj_no OFFSET 0) t " +
		"WHERE c.why = {RETIRE} AND c.obj_no > $1 AND c.obj_no <= $2 AND (SELECT o.type_no FROM {obj} o WHERE o.obj_no = c.obj_no) = $3 AND NOT " + isoStaged("c.obj_no") + diffReturning
)

// diffRetireIdentsSQL closes the identifiers of the objects of a range the run retires: a closed object has none, as a KG built from nothing has no such object (ADR-0265).
var diffRetireIdentsSQL = "WITH h AS (SELECT o.obj_no, o.ref, o.type_no, " + pgschema.IdentRowHashExpr("i") + " AS h FROM {objrun} c CROSS JOIN LATERAL (SELECT o.obj_no, o.ref, o.type_no FROM {obj} o " +
	"WHERE o.obj_no = c.obj_no OFFSET 0) o CROSS JOIN LATERAL (SELECT i.scheme, i.value, i.scope FROM {ident} i WHERE i.obj_no = c.obj_no AND i.seq_to IS NULL OFFSET 0) i " +
	"WHERE c.why = {RETIRE} AND c.obj_no > $1 AND c.obj_no <= $2 AND NOT " + isoStaged("c.obj_no") + ") " +
	"INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, old_hash) SELECT {KI}, type_no, ref, h, obj_no, {CR}, h FROM h" + diffReturning

// diffCloseLinks closes the links of the KG in k (link_no) that the run did not stage and that do not stay (isoKGLinkStays, the condition
// the check of the cardinality counts the places of the KG by). A link may be found by more than one source, or twice by one: it is written
// once.
var diffCloseLinks = "INSERT INTO {drow} (kind, type_no, ref, entity_no, change_kind, old_hash) SELECT {KL}, l.type_no, l.ref, l.link_no, {CR}, l.content_hash " +
	"FROM (SELECT DISTINCT link_no FROM k) k CROSS JOIN LATERAL (SELECT l.* FROM {link} l WHERE l.link_no = k.link_no OFFSET 0) l " +
	"WHERE NOT " + isoHas("{stlink}", "x.link_no = l.link_no") + " AND NOT " + isoKGLinkStays("l") + " ON CONFLICT DO NOTHING" + diffReturning

// The links of the KG that may close: the ones at an object of a range the run retires, the ones a record of a range of the run made (a
// resolved reference of its From end), and the ones of a range the isolation took out.
var (
	diffRetireLinksSQL = "WITH k AS (SELECT k.link_no FROM {objrun} c CROSS JOIN LATERAL (SELECT k.link_no FROM {link} k WHERE k.src = c.obj_no " +
		"UNION SELECT k.link_no FROM {link} k WHERE k.dst = c.obj_no) k WHERE c.why = {RETIRE} AND c.obj_no > $1 AND c.obj_no <= $2 AND NOT " + isoStaged("c.obj_no") + ") " + diffCloseLinks
	diffRefLinksSQL = "WITH k AS (SELECT f.target_no AS link_no FROM {rec} c CROSS JOIN LATERAL (SELECT f.target_no FROM {rref} f WHERE f.src_no = c.src_no AND f.dataset_no = c.dataset_no " +
		"AND f.key = c.key AND f.role = {FROM} AND f.state = {FOUND} AND f.target_no IS NOT NULL OFFSET 0) f WHERE c.rid > $1 AND c.rid <= $2) " + diffCloseLinks
	diffIsoLinksSQL = "WITH k AS (SELECT entity_no AS link_no FROM {iso} WHERE kind = {KLINK} AND entity_no > $1 AND entity_no <= $2) " + diffCloseLinks
	// diffOrphanLinksSQL: a run that computes everything of its source reads every record of it, so a link only that source made that has no
	// resolved reference of a record at its From end is held by no record (isoKGLinkStays), though no record or isolation names it
	diffOrphanLinksSQL = "WITH k AS (SELECT l.link_no FROM {link} l WHERE l.link_no > $1 AND l.link_no <= $2 AND " + isoOnlyOfFullSource("l") + " AND NOT " +
		isoHas("{rref}", "x.role = {FROM} AND x.target_no = l.link_no AND x.state = {FOUND}") + ") " + diffCloseLinks
)

// diffLinksSQL is the links of a range the run staged that are new, whose content is not the one the KG has open, or whose list of records names one that does not make
// the link any more (diffGoneRef). The list is not part of the content, so a list that only says more records (a merge puts two together) is left as it is.
var diffLinksSQL = "INSERT INTO {drow} (kind, type_no, ref, entity_no, change_kind, old_hash, new_hash) " +
	"SELECT {KL}, d.type_no, d.ref, d.link_no, CASE WHEN d.old IS NULL THEN {CA} ELSE {CC} END, d.old, d.content_hash FROM (" +
	"SELECT l.link_no, l.ref, l.type_no, l.content_hash, (SELECT k.content_hash FROM {link} k WHERE k.link_no = l.link_no) AS old, " +
	"EXISTS (SELECT 1 FROM {link} k CROSS JOIN LATERAL jsonb_array_elements_text(k.source_refs) e(v) WHERE k.link_no = l.link_no AND k.source_refs <> l.source_refs AND " +
	diffGoneRef("e.v", "k.link_no") + ") AS refs FROM {stlink} l WHERE l.link_no > $1 AND l.link_no <= $2) d WHERE d.old IS NULL OR d.old <> d.content_hash OR d.refs" + diffReturning

// diffGoneRef is the condition that the reference ref (the id of the source, then the dataset and the key of a record) is of a record that the run saw change or end, or read
// again as not solved, and that does not make the link link_no now: what the link says it comes from is not so any more (ADR-0265).
func diffGoneRef(ref, link string) string {
	why := expNum(pgschema.CalcWhyChanged) + ", " + expNum(pgschema.CalcWhyClosed) + ", " + expNum(pgschema.CalcWhyReleased) + ", " + expNum(pgschema.CalcWhyUnresolved)
	return "EXISTS (SELECT 1 FROM {srcst} s CROSS JOIN LATERAL (SELECT c.rid FROM {ds} d CROSS JOIN LATERAL (SELECT c.rid FROM {rec} c WHERE c.src_no = s.src_no " +
		"AND c.dataset_no = d.dataset_no AND c.key = replace(substr(" + ref + ", length(split_part(" + ref + ", '/', 1)) + length(split_part(" + ref + ", '/', 2)) + 3), '|', chr(31)) " +
		"AND c.why IN (" + why + ") AND " + keptOut("c") + " OFFSET 0) c WHERE d.dataset_id = split_part(" + ref + ", '/', 2) OFFSET 0) c WHERE s.source_id = split_part(" + ref + ", '/', 1) " +
		"AND NOT EXISTS (SELECT 1 FROM {cref} x WHERE x.rid = c.rid AND x.role = {FROM} AND x.target_no = " + link + "))"
}

// diffGoneRefsSQL is the links the records of a range made that the run did not stage and that stay, and whose list of records names one that does not make them any more:
// the name is taken out of the list, and a list that is empty then names a record that makes the link and that the run did not read. The link is staged so and written as
// changed.
var diffGoneRefsSQL = "WITH k AS (SELECT DISTINCT f.target_no AS link_no FROM {rec} c CROSS JOIN LATERAL (SELECT f.target_no FROM {rref} f WHERE f.src_no = c.src_no " +
	"AND f.dataset_no = c.dataset_no AND f.key = c.key AND f.role = {FROM} AND f.state = {FOUND} AND f.target_no IS NOT NULL OFFSET 0) f WHERE c.rid > $1 AND c.rid <= $2), " +
	"g AS (SELECT l.* FROM k CROSS JOIN LATERAL (SELECT l.* FROM {link} l WHERE l.link_no = k.link_no OFFSET 0) l WHERE NOT " + isoHas("{stlink}", "x.link_no = l.link_no") +
	" AND " + isoKGLinkStays("l") + " AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(l.source_refs) e(v) WHERE " + diffGoneRef("e.v", "l.link_no") + ")), " +
	"n AS (SELECT g.*, COALESCE((SELECT jsonb_agg(e.v ORDER BY e.i) FROM jsonb_array_elements_text(g.source_refs) WITH ORDINALITY e(v, i) WHERE NOT " + diffGoneRef("e.v", "g.link_no") + "), " +
	"(SELECT jsonb_build_array(s.source_id || '/' || d.dataset_id || '/' || replace(f.key, chr(31), '|')) FROM {rref} f JOIN {srcst} s ON s.src_no = f.src_no " +
	"JOIN {ds} d ON d.dataset_no = f.dataset_no WHERE f.role = {FROM} AND f.target_no = g.link_no AND f.state = {FOUND} AND NOT EXISTS (SELECT 1 FROM {rec} c " +
	"WHERE c.src_no = f.src_no AND c.dataset_no = f.dataset_no AND c.key = f.key) ORDER BY f.src_no, f.dataset_no, f.key LIMIT 1), g.source_refs) AS refs FROM g), " +
	"ins AS (INSERT INTO {stlink} (link_no, ref, def_no, type_no, src, dst, discriminator, grade, basis, doc, source_refs, content_hash, row_hash) " +
	"SELECT link_no, ref, 0, type_no, src, dst, discriminator, grade, basis, doc, refs, content_hash, row_hash FROM n WHERE refs <> source_refs " +
	"ON CONFLICT (link_no) DO NOTHING RETURNING link_no, type_no, ref, content_hash) " +
	"INSERT INTO {drow} (kind, type_no, ref, entity_no, change_kind, old_hash, new_hash) SELECT {KL}, type_no, ref, link_no, {CC}, content_hash, content_hash FROM ins" + diffReturning

// The keys the run binds (calc_newkey) that the index of the KG does not have: the key $4 keys after the place ($1, $2, $3) ends a unit, and
// a key row names the key by its hash (KeyRowHash), which is the tie of the rows of one object too.
const diffKeyEndSQL = "SELECT type_no, ctx_no, sig_hash FROM {newkey} WHERE (type_no, ctx_no, sig_hash) > ($1, $2, $3) ORDER BY type_no, ctx_no, sig_hash OFFSET $4 LIMIT 1"

func diffKeysSQL(last bool) string {
	upTo := " AND (n.type_no, n.ctx_no, n.sig_hash) <= ($4, $5, $6)"
	if last {
		upTo = ""
	}
	h := pgschema.KeyRowHashExpr("n")
	return "INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, new_hash, ctx_no, sig_hash) SELECT {KK}, n.type_no, " +
		"COALESCE((SELECT so.ref FROM {stobj} so WHERE so.obj_no = n.obj_no), (SELECT o.ref FROM {obj} o WHERE o.obj_no = n.obj_no)), " + h + ", n.obj_no, {CA}, " + h + ", n.ctx_no, n.sig_hash " +
		"FROM {newkey} n WHERE (n.type_no, n.ctx_no, n.sig_hash) > ($1, $2, $3)" + upTo + " AND NOT " +
		isoHas("{okey}", "x.type_no = n.type_no AND x.ctx_no = n.ctx_no AND x.sig_hash = n.sig_hash AND x.obj_no = n.obj_no") + diffReturning
}

// The lines of the index of a key the run gives another object (calc_newkey): the line of the old object is taken away, before the new one is written.
func diffMovedSQL(last bool) string {
	upTo := " AND (n.type_no, n.ctx_no, n.sig_hash) <= ($4, $5, $6)"
	if last {
		upTo = ""
	}
	h := pgschema.KeyRowHashExpr("k")
	return "INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, old_hash, ctx_no, sig_hash) SELECT {KK}, k.type_no, o.ref, " + h + ", k.obj_no, {CR}, " + h +
		", k.ctx_no, k.sig_hash FROM {newkey} n JOIN {okey} k ON k.type_no = n.type_no AND k.ctx_no = n.ctx_no AND k.sig_hash = n.sig_hash AND k.obj_no <> n.obj_no " +
		"JOIN {obj} o ON o.obj_no = k.obj_no WHERE (n.type_no, n.ctx_no, n.sig_hash) > ($1, $2, $3)" + upTo +
		" AND NOT EXISTS (SELECT 1 FROM {drow} r WHERE r.kind = {KK} AND r.type_no = k.type_no AND r.ref = o.ref AND r.tie = " + h + ")" + diffReturning
}

// The line of a key that is nobody's is taken away (ADR-0266 decision 2.4).
func diffDisputedSQL() string {
	h := pgschema.KeyRowHashExpr("k")
	return "INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, old_hash, ctx_no, sig_hash) SELECT {KK}, k.type_no, o.ref, " + h + ", k.obj_no, {CR}, " + h +
		", k.ctx_no, k.sig_hash FROM {dropped} g JOIN {okey} k ON k.type_no = g.type_no AND k.ctx_no = g.ctx_no AND k.sig_hash = g.sig_hash " +
		"JOIN {obj} o ON o.obj_no = k.obj_no WHERE g.round_no = " + strconv.Itoa(disputedRound) + diffReturning
}

// The lines of the index that a marked object has and no record gives it any more are taken away (identify_gone.go): an object that a record is bound to keeps the lines a
// record bound in this run gives (xkHeld) and the ones the run binds; an object nothing is bound to keeps its lines, by which its record finds it when it is back.
func diffUnheldSQL() string {
	h := pgschema.KeyRowHashExpr("k")
	return "INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, old_hash, ctx_no, sig_hash) SELECT {KK}, k.type_no, o.ref, " + h + ", k.obj_no, {CR}, " + h +
		", k.ctx_no, k.sig_hash FROM {xkey} g JOIN {okey} k ON k.obj_no = g.key_no JOIN {obj} o ON o.obj_no = k.obj_no WHERE g.kind = " + expNum(xkStale) +
		" AND " + isoHas("{cref}", "x.role = {IDENT} AND x.target_no = g.key_no AND x.state = {FOUND}") +
		" AND NOT " + isoHas("{xkey}", "x.kind = "+expNum(xkHeld)+" AND x.key_no = k.obj_no AND x.key_hash = k.sig_hash") +
		" AND NOT " + isoHas("{newkey}", "x.type_no = k.type_no AND x.ctx_no = k.ctx_no AND x.sig_hash = k.sig_hash") +
		" AND NOT " + isoHas("{dropped}", "x.type_no = k.type_no AND x.ctx_no = k.ctx_no AND x.sig_hash = k.sig_hash AND x.round_no = "+strconv.Itoa(disputedRound)) + diffReturning
}

// The lines of an object that stands on an object of a decision, which no record bound in this run gives it, are taken away when the run brings back an object the
// decision had closed, that is when it splits (ADR-0266 decision 2): the records are under their own parents again, so what was made for them under the one that stayed
// stands for nothing, and a record that gave such a key would find another object's child by it. An object nothing is bound to keeps its lines.
func diffLeftSQL() string {
	h := pgschema.KeyRowHashExpr("k")
	held := "x.kind = " + expNum(xkHeldAt) + " AND x.key_no = k.obj_no AND x.key_hash "
	return "INSERT INTO {drow} (kind, type_no, ref, tie, entity_no, change_kind, old_hash, ctx_no, sig_hash) SELECT {KK}, k.type_no, o.ref, " + h + ", k.obj_no, {CR}, " + h +
		", k.ctx_no, k.sig_hash FROM {xkey} g JOIN {okey} k ON k.obj_no = g.key_no JOIN {obj} o ON o.obj_no = k.obj_no WHERE g.kind = " + expNum(xkGone) +
		" AND (SELECT true FROM {xkey} d JOIN {xkey} v ON v.kind = " + expNum(xkRevived) + " AND v.key_no = d.key_no WHERE d.kind = " + expNum(xkDecided) + " LIMIT 1) IS NOT NULL" +
		" AND " + isoHas("{xkey}", held+">= ''::bytea") +
		" AND NOT " + isoHas("{xkey}", held+"= int8send(k.ctx_no) || k.sig_hash") +
		" AND NOT " + isoHas("{newkey}", "x.type_no = k.type_no AND x.ctx_no = k.ctx_no AND x.sig_hash = k.sig_hash") +
		" AND NOT EXISTS (SELECT 1 FROM {drow} r WHERE r.kind = {KK} AND r.type_no = k.type_no AND r.ref = o.ref AND r.tie = " + h + ")" + diffReturning
}

// The order: the plan is written from the counts, and the rows of a kind and a type ($1, $2) after the place ($3, $4) are numbered in the
// order of their id and tie, $5 being how many of them are numbered already and $6 the most rows of a chunk; the row $5 rows after the place
// (diffEndSQL) ends a unit that is not the last ($7, $8). The first kind and type of the plan is the one after the place (-1, -1).
const (
	diffPlanSQL = "INSERT INTO {dplan} (kind, type_no, lines, ord, chunk_no) SELECT * FROM unnest($1::text::smallint[], $2::text::smallint[], $3::text::int[], $4::text::bigint[], $5::text::int[])"
	diffNextSQL = "SELECT kind, type_no, lines FROM {dplan} WHERE (kind, type_no) > ($1, $2) ORDER BY kind, type_no LIMIT 1"
	diffEndSQL  = "SELECT ref, tie FROM {drow} WHERE kind = $1 AND type_no = $2 AND (ref, tie) > ($3, $4) ORDER BY ref, tie OFFSET $5 LIMIT 1"
)

func diffOrderSQL(last bool) string {
	upTo := " AND (r.ref, r.tie) <= ($7, $8)"
	if last {
		upTo = ""
	}
	return "INSERT INTO {diff} (ord, chunk_no, kind, type_no, entity_no, ref, change_kind, old_hash, new_hash, ctx_no, sig_hash) " +
		"SELECT p.ord + r.o, p.chunk_no + ((r.o - 1) / $6)::int, r.kind, r.type_no, r.entity_no, r.ref, r.change_kind, r.old_hash, r.new_hash, r.ctx_no, r.sig_hash " +
		"FROM (SELECT r.*, $5::bigint + row_number() OVER (ORDER BY r.ref, r.tie) AS o FROM {drow} r WHERE r.kind = $1 AND r.type_no = $2 AND (r.ref, r.tie) > ($3, $4)" + upTo + ") r " +
		"CROSS JOIN (SELECT ord, chunk_no FROM {dplan} WHERE kind = $1 AND type_no = $2) p"
}
