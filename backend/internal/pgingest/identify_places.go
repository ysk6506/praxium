package pgingest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"slices"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// Where the objects of the decisions stand (ADR-0266 decision 4), found once, after the keys of the records of the run are made: by the key that makes the id of the
// object when a record gives it, else by the first keys of its representative records, else by the keys the decision keeps of it. The keys are read from the records of the
// run and, for the other records, from the copy of their keys, so that what is found is what the records give after the run. What the decisions make of the places
// (ingest.DecisionTreesOf) is written to calc_place, and when a record of the run stands at a place, the objects of the decision and their keys are marked, so that
// the range takes every record of them (identify_scope.go).

// placeKey is one key at a place: its type, the signature the record gives (before the parents of the contexts are taken in) and the signatures of its parents.
type placeKey struct {
	typ int
	raw string
	anc string
}

// placeHit is a row of a key a record gives that may be the place of an object.
type placeHit struct {
	key placeKey
	// ctx is the parent the key stands under, -1 when it is not known yet.
	ctx int64
	// src, feed and ord say which key of which feed it is, and run that the record is one of the run.
	src       int64
	feed, ord int
	run       bool
}

// notInRun says that the record of the row y of the copy of the keys is not one of the run, whose kept rows are of before the run.
const notInRun = "(SELECT true FROM {rec} c WHERE c.src_no = y.src_no AND c.dataset_no = y.dataset_no AND c.key = y.key LIMIT 1) IS NULL"

// stillGiven says that the key of the row y is given after the run: its record is not of the run, or gives it still.
const stillGiven = "(" + notInRun + " OR (SELECT true FROM {rec} c JOIN {key} k ON k.rid = c.rid WHERE c.src_no = y.src_no AND c.dataset_no = y.dataset_no AND c.key = y.key " +
	"AND k.feed_no = y.feed_no AND k.type_no = y.type_no AND k.sig_hash = y.sig_hash AND k.anc_sigs IS NOT DISTINCT FROM y.anc_sigs LIMIT 1) IS NOT NULL)"

// keptCols and runCols are the columns of a hit of the copy of the keys (y) and of the keys of the run (k, with the record c).
const (
	keptCols = "y.type_no, encode(y.sig_hash, 'hex'), COALESCE(y.anc_sigs::text, ''), y.ctx_no, y.src_no, y.feed_no, y.key_ord, false"
	runCols  = "k.type_no, encode(k.sig_hash, 'hex'), COALESCE(k.anc_sigs::text, ''), CASE WHEN k.anc_types IS NULL THEN 0 ELSE -1 END, c.src_no, k.feed_no, k.key_ord, true"
)

// The three ways a place is found, each by the value the first column of a hit has: the id a key makes, the hash of a representative record and the signature a
// decision keeps.
var (
	naturalHitsSQL = "SELECT y.cand_ref, " + keptCols + " FROM {rkey} y WHERE y.cand_ref = ANY($1::text::text[]) AND " + stillGiven +
		" UNION ALL SELECT k.cand_ref, " + runCols + " FROM {key} k CROSS JOIN LATERAL (SELECT x.src_no FROM {rec} x WHERE x.rid = k.rid LIMIT 1) c " +
		"WHERE k.cand_ref = ANY($1::text::text[]) AND NOT k.held"
	recordHitsSQL = "SELECT encode(y.rec_hash, 'hex'), " + keptCols + " FROM {rkey} y WHERE y.rec_hash = ANY($1::text::bytea[]) AND " + notInRun +
		" UNION ALL SELECT encode(c.hash, 'hex'), " + runCols + " FROM (SELECT x.rid, x.src_no, substring(sha256(convert_to(s.source_id || chr(31) || d.dataset_id || chr(31) || x.key, 'UTF8')) " +
		"from 1 for 16) AS hash FROM {rec} x JOIN " + pgschema.TableSourceDataset + " d ON d.dataset_no = x.dataset_no JOIN source_state s ON s.src_no = x.src_no) c " +
		"JOIN {key} k ON k.rid = c.rid AND NOT k.held WHERE c.hash = ANY($1::text::bytea[])"
	listedHitsSQL = "SELECT encode(y.sig_hash, 'hex'), " + keptCols + " FROM {rkey} y WHERE y.type_no = ANY($2::text::smallint[]) AND y.ctx_no = 0 AND y.sig_hash = ANY($1::text::bytea[]) AND " + notInRun +
		" UNION ALL SELECT encode(k.sig_hash, 'hex'), " + runCols + " FROM {key} k CROSS JOIN LATERAL (SELECT x.src_no FROM {rec} x WHERE x.rid = k.rid LIMIT 1) c " +
		"WHERE k.sig_hash = ANY($1::text::bytea[]) AND k.anc_types IS NULL AND NOT k.held"
)

// placeFinder reads the hits of the places.
type placeFinder struct {
	r  *identRun
	tx *sql.Tx
	// ords are the place of each key of each feed in the order of the model, and feeds the id of each feed.
	ords  map[[3]int]int
	feeds map[[2]int]string
}

func (r *identRun) placeFinder(tx *sql.Tx) placeFinder {
	f := placeFinder{r: r, tx: tx, ords: map[[3]int]int{}, feeds: map[[2]int]string{}}
	for _, feed := range r.st.Feeds {
		f.feeds[[2]int{int(feed.SrcNo), feed.Feed}] = feed.ID
		for _, k := range feed.Keys {
			f.ords[[3]int{int(feed.SrcNo), feed.Feed, k.Ord}] = k.ModelOrd
		}
	}
	return f
}

// hits runs one of the statements of the hits and gives them by the value of their first column.
func (f placeFinder) hits(ctx context.Context, what, query string, args ...any) (map[string][]placeHit, error) {
	q := f.r.q(query)
	f.r.saw(f.tx, what, q, args...)
	rows, err := f.tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, dbErr(err, what)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]placeHit{}
	for rows.Next() {
		var by string
		var h placeHit
		if err := rows.Scan(&by, &h.key.typ, &h.key.raw, &h.key.anc, &h.ctx, &h.src, &h.feed, &h.ord, &h.run); err != nil {
			return nil, dbErr(err, what)
		}
		out[by] = append(out[by], h)
	}
	return out, dbErr(rows.Err(), what)
}

// firstOfRecord is, of the keys the hits give of one representative record of a side, the first of each record and feed by the order of the model.
func (f placeFinder) firstOfRecord(hits []placeHit, typ int, feed string) []placeHit {
	best := map[[3]int]placeHit{}
	order := func(h placeHit) int { return f.ords[[3]int{int(h.src), h.feed, h.ord}] }
	for _, h := range hits {
		if h.key.typ != typ || f.feeds[[2]int{int(h.src), h.feed}] != feed {
			continue
		}
		at := [3]int{int(h.src), h.feed, 0}
		if h.run {
			at[2] = 1
		}
		if old, ok := best[at]; !ok || order(h) < order(old) || (order(h) == order(old) && h.key.raw < old.key.raw) {
			best[at] = h
		}
	}
	out := make([]placeHit, 0, len(best))
	for _, h := range best {
		out = append(out, h)
	}
	return out
}

// found are the hits of every object of the rows.
func (f placeFinder) found(ctx context.Context, rows []identRow) (map[string][]placeHit, error) {
	var objects []string
	for _, row := range rows {
		objects = append(objects, row.Sides[0].Object, row.Sides[1].Object)
	}
	natural, err := f.hits(ctx, "find the places of the objects of the decisions by their ids", naturalHitsSQL, textArray(objects))
	if err != nil {
		return nil, err
	}
	out := map[string][]placeHit{}
	add := map[string][]placeHit{}
	for _, u := range unplaced(rows, out) {
		add[u.side.Object] = ofType(natural[u.side.Object], u.typ)
	}
	addPlaces(out, add)
	if err := f.byRecords(ctx, rows, out); err != nil {
		return nil, err
	}
	return out, f.byKeys(ctx, rows, out)
}

// unplacedSide is a side of a row that has no place yet, with the type of the row.
type unplacedSide struct {
	typ  int
	side identSide
}

func unplaced(rows []identRow, out map[string][]placeHit) []unplacedSide {
	var sides []unplacedSide
	for _, row := range rows {
		for _, side := range row.Sides {
			if len(out[side.Object]) == 0 {
				sides = append(sides, unplacedSide{row.Type, side})
			}
		}
	}
	return sides
}

// addPlaces adds the hits found for the sides that had none, after all of them are looked for, so that two rows of one object add to it alike.
func addPlaces(out, found map[string][]placeHit) {
	for object, h := range found {
		out[object] = append(out[object], h...)
	}
}

// byRecords finds the places of the sides that have none by their representative records.
func (f placeFinder) byRecords(ctx context.Context, rows []identRow, out map[string][]placeHit) error {
	sides := unplaced(rows, out)
	var hashes []string
	for _, u := range sides {
		for _, p := range u.side.Records {
			hashes = append(hashes, `\x`+p.Hash)
		}
	}
	if len(hashes) == 0 {
		return nil
	}
	hits, err := f.hits(ctx, "find the places of the objects of the decisions by their records", recordHitsSQL, textArray(hashes))
	if err != nil {
		return err
	}
	add := map[string][]placeHit{}
	for _, u := range sides {
		for _, p := range u.side.Records {
			add[u.side.Object] = append(add[u.side.Object], f.firstOfRecord(hits[p.Hash], u.typ, p.Feed)...)
		}
	}
	addPlaces(out, add)
	return nil
}

// byKeys finds the places of the sides that have none still by the keys the decision keeps of them.
func (f placeFinder) byKeys(ctx context.Context, rows []identRow, out map[string][]placeHit) error {
	sides := unplaced(rows, out)
	var sigs, types []string
	for _, u := range sides {
		for _, k := range u.side.Keys {
			sigs, types = append(sigs, `\x`+k), append(types, strconv.Itoa(u.typ))
		}
	}
	if len(sigs) == 0 {
		return nil
	}
	hits, err := f.hits(ctx, "find the places of the objects of the decisions by their keys", listedHitsSQL, textArray(sigs), textArray(types))
	if err != nil {
		return err
	}
	add := map[string][]placeHit{}
	for _, u := range sides {
		for _, k := range u.side.Keys {
			add[u.side.Object] = append(add[u.side.Object], ofType(hits[k], u.typ)...)
		}
	}
	addPlaces(out, add)
	return nil
}

// ofType are the hits of keys of the type.
func ofType(hits []placeHit, typ int) []placeHit {
	var out []placeHit
	for _, h := range hits {
		if h.key.typ == typ {
			out = append(out, h)
		}
	}
	return out
}

// placeSet is the places of the objects, each key told by a hash of it.
type placeSet struct {
	keys map[ingest.KeyHash]placeKey
	of   map[string][]ingest.KeyHash
}

func placesOf(found map[string][]placeHit) placeSet {
	p := placeSet{keys: map[ingest.KeyHash]placeKey{}, of: map[string][]ingest.KeyHash{}}
	for object, hits := range found {
		for _, h := range hits {
			sum := sha256.Sum256([]byte(strconv.Itoa(h.key.typ) + " " + h.key.raw + " " + h.key.anc))
			id := ingest.KeyHash(sum[:16])
			p.keys[id] = h.key
			if !slices.Contains(p.of[object], id) {
				p.of[object] = append(p.of[object], id)
			}
		}
	}
	return p
}

// placeRows are the rows of calc_place, as the columns of the arrays they are written from.
type placeRows struct{ kinds, refs, others, sides, types, raws, ancs []string }

func (w *placeRows) add(kind int, ref, other string, side int, k placeKey) {
	w.kinds, w.refs, w.others, w.sides = append(w.kinds, strconv.Itoa(kind)), append(w.refs, ref), append(w.others, other), append(w.sides, strconv.Itoa(side))
	w.types, w.raws, w.ancs = append(w.types, strconv.Itoa(k.typ)), append(w.raws, k.raw), append(w.ancs, k.anc)
}

// placeRowsOf are what the decisions make of the places: every key of the objects of a tree of same, with the survivor and the number of the tree, and the keys of each
// side of a different, with the object the groups of the keys are kept from and the number of the decision.
func placeRowsOf(rows []identRow, p placeSet) (placeRows, [][2]string) {
	decisions := make([]ingest.GroupDecision, len(rows))
	for i, row := range rows {
		decisions[i] = ingest.GroupDecision{Same: row.Same, Survivor: row.Survivor,
			Sides: [2]ingest.GroupSide{{ID: row.Sides[0].Object}, {ID: row.Sides[1].Object}}}
	}
	found, apart, against := ingest.DecisionTreesOf(decisions, p.of)
	var out placeRows
	trees := map[string]int{}
	objects := make([]string, 0, len(found))
	for object := range found {
		objects = append(objects, object)
	}
	slices.Sort(objects)
	for _, object := range objects {
		t := found[object]
		if _, ok := trees[t.Tree]; !ok {
			trees[t.Tree] = len(trees)
		}
		for _, id := range p.of[object] {
			out.add(placeSame, object, t.Root, trees[t.Tree], p.keys[id])
		}
	}
	for _, a := range apart {
		for _, id := range a.Keys {
			out.add(placeBan, a.Banned, "d"+strconv.Itoa(a.Row), a.Side, p.keys[id])
		}
	}
	return out, against
}

const placePutSQL = "INSERT INTO {place} (kind, ref, other, side, type_no, raw, anc_sigs) SELECT u.kind, u.ref, u.other, u.side, u.typ, decode(u.raw, 'hex'), NULLIF(u.anc, '')::bytea[] " +
	"FROM unnest($1::text::smallint[], $2::text::text[], $3::text::text[], $4::text::smallint[], $5::text::smallint[], $6::text::text[], $7::text::text[]) u(kind, ref, other, side, typ, raw, anc)"

// places is the unit that finds where the objects of the decisions stand.
func (r *identRun) places(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if err := r.analyze(ctx, tx, pgschema.TableCalcRecord, pgschema.TableCalcKey); err != nil {
		return err
	}
	found, err := r.placeFinder(tx).found(ctx, st.Decisions)
	if err != nil {
		return err
	}
	rows, against := placeRowsOf(st.Decisions, placesOf(found))
	st.Places, st.Against = len(rows.kinds), against
	if st.Places > 0 {
		if _, err := r.exec(ctx, tx, "write where the objects of the decisions stand", r.q(placePutSQL), textArray(rows.kinds), textArray(rows.refs), textArray(rows.others),
			textArray(rows.sides), textArray(rows.types), textArray(rows.raws), textArray(rows.ancs)); err != nil {
			return err
		}
		if err := r.analyze(ctx, tx, pgschema.TableCalcPlace); err != nil {
			return err
		}
	}
	if err := r.markPlaces(ctx, tx, found); err != nil {
		return err
	}
	st.Phase = phaseGone
	return nil
}

// marks are the marks of the range a decision makes.
type marks struct{ kinds, nos, hashes []string }

func (m *marks) add(kind int16, no int64, hash string) {
	m.kinds, m.nos, m.hashes = append(m.kinds, expNum(kind)), append(m.nos, strconv.FormatInt(no, 10)), append(m.hashes, hash)
}

// touched are the decisions that a record of the run stands at a place of.
func touched(rows []identRow, found map[string][]placeHit) []identRow {
	inRun := func(side identSide) bool {
		return slices.ContainsFunc(found[side.Object], func(h placeHit) bool { return h.run })
	}
	var out []identRow
	for _, row := range rows {
		if inRun(row.Sides[0]) || inRun(row.Sides[1]) {
			out = append(out, row)
		}
	}
	return out
}

// numbersByRef are the numbers of the objects of the ids.
func (r *identRun) numbersByRef(ctx context.Context, tx *sql.Tx, refs []string) (map[string]int64, error) {
	query := r.q("SELECT o.ref, o.obj_no FROM {obj} o WHERE o.ref = ANY($1::text::text[])")
	r.saw(tx, "read the numbers of the objects of the decisions", query, textArray(refs))
	rows, err := tx.QueryContext(ctx, query, textArray(refs))
	if err != nil {
		return nil, dbErr(err, "read the numbers of the objects of the decisions")
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var ref string
		var no int64
		if err := rows.Scan(&ref, &no); err != nil {
			return nil, dbErr(err, "read the number of an object")
		}
		out[ref] = no
	}
	return out, dbErr(rows.Err(), "read the numbers of the objects of the decisions")
}

// followSQL are the objects the ids of $1 stand for by the history: themselves and what each went into by its last event, while that is a merge.
const followSQL = "WITH RECURSIVE f(no, hop) AS (SELECT o.obj_no, 0 FROM {obj} o WHERE o.ref = ANY($1::text::text[]) UNION SELECT e.into_obj_no, f.hop + 1 FROM f " +
	"CROSS JOIN LATERAL (SELECT x.event_kind, x.into_obj_no FROM {idev} x WHERE x.retired_obj_no = f.no ORDER BY x.change_seq DESC, x.ord DESC LIMIT 1) e " +
	"WHERE e.event_kind = 'merge' AND f.hop < 64) SELECT DISTINCT no FROM f"

// standingFor are the numbers of the objects the ids stand for.
func (r *identRun) standingFor(ctx context.Context, tx *sql.Tx, refs []string) ([]int64, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	query := r.q(followSQL)
	r.saw(tx, "read the objects of the decisions that changed", query, textArray(refs))
	rows, err := tx.QueryContext(ctx, query, textArray(refs))
	if err != nil {
		return nil, dbErr(err, "read the objects of the decisions that changed")
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var no int64
		if err := rows.Scan(&no); err != nil {
			return nil, dbErr(err, "read the number of an object")
		}
		out = append(out, no)
	}
	return out, dbErr(rows.Err(), "read the objects of the decisions that changed")
}

// markFound marks the keys the places of an object were found by.
func markFound(m *marks, hits []placeHit) {
	for _, h := range hits {
		if h.ctx >= 0 {
			m.add(xkKeyAt, h.ctx*scopeCtxStep+int64(h.key.typ), h.key.raw)
		}
	}
}

// decidedGoneSQL marks as objects the records may move away from (identify_gone.go) the ones of $1 that may be parents: a decision moves records without their having
// changed, and what stands on the object is identified again as it is when a key of the object changed.
const decidedGoneSQL = "INSERT INTO {xkey} (kind, key_no, key_hash) SELECT {XG}::smallint, o.obj_no, ''::bytea FROM {obj} o WHERE o.obj_no = ANY($1::text::bigint[]) " +
	"AND (o.type_no = ANY({parents}) OR EXISTS (SELECT 1 FROM {okey} k WHERE k.type_no = ANY({ctxtypes}) AND k.ctx_no = o.obj_no) " +
	"OR EXISTS (SELECT 1 FROM {link} l WHERE l.dst = o.obj_no AND l.type_no = ANY({ctxlinks}))) ON CONFLICT DO NOTHING"

// shakeDecided notes the objects of the decisions that changed, whose dependents are read again.
func (r *identRun) shakeDecided(ctx context.Context, tx *sql.Tx, standing []int64) error {
	if len(standing) == 0 {
		return nil
	}
	nos := make([]string, len(standing))
	for i, n := range standing {
		nos[i] = strconv.FormatInt(n, 10)
	}
	n, err := r.exec(ctx, tx, "note the objects the decisions move records of", r.goneQuery(decidedGoneSQL), textArray(nos))
	r.st.Lost += n
	return err
}

// markPlaces marks what the range takes for the decisions: the objects and the keys of the ones a record of the run stands at, and of the ones that changed or were
// withdrawn (ADR-0266 decisions 6 and 9), with the keys the changed rows keep of their objects.
func (r *identRun) markPlaces(ctx context.Context, tx *sql.Tx, found map[string][]placeHit) error {
	stored, err := r.hasStored(ctx, tx)
	if !stored || err != nil {
		return err
	}
	due := map[string]bool{}
	for _, p := range r.st.Due {
		due[p[0]+"|"+p[1]] = true
	}
	var m marks
	var changed []string
	for _, p := range r.st.Withdrawn {
		changed = append(changed, p[0], p[1])
	}
	for _, row := range r.st.Decisions {
		if !due[pairOfRow(row)[0]+"|"+pairOfRow(row)[1]] {
			continue
		}
		for _, side := range row.Sides {
			changed = append(changed, side.Object)
			for _, k := range side.Keys {
				m.add(xkKeyAt, int64(row.Type), k)
			}
		}
	}
	var refs []string
	for _, row := range touched(r.st.Decisions, found) {
		refs = append(refs, row.Sides[0].Object, row.Sides[1].Object)
	}
	numbers, err := r.numbersByRef(ctx, tx, refs)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		if no, ok := numbers[ref]; ok {
			m.add(xkObjNew, no, "")
		}
		markFound(&m, found[ref])
	}
	standing, err := r.standingFor(ctx, tx, changed)
	if err != nil {
		return err
	}
	for _, no := range standing {
		m.add(xkObjNew, no, "")
	}
	if err := r.shakeDecided(ctx, tx, standing); err != nil {
		return err
	}
	for _, ref := range changed {
		markFound(&m, found[ref])
	}
	if len(m.kinds) == 0 {
		return nil
	}
	_, err = r.exec(ctx, tx, "mark what the decisions reach", r.q("INSERT INTO {xkey} (kind, key_no, key_hash) SELECT DISTINCT u.kind, u.no, decode(u.hash, 'hex') "+
		"FROM unnest($1::text::smallint[], $2::text::bigint[], $3::text::text[]) u(kind, no, hash) ON CONFLICT DO NOTHING"),
		textArray(m.kinds), textArray(m.nos), textArray(m.hashes))
	return err
}
