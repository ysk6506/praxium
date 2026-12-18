package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The lines of the index that hang from a merged parent (ADR-0263): the ledger makes, for each child whose key has the absorbed object for a parent, a line under the survivor, and
// writes the lines it made in the record of the merge (dup_merge.moves) so that a split takes them away. Nothing is moved or deleted: the lines the children had stay, so a
// split finds the index as it was before the merge.

// reasonScore is the score of a candidate that a merge raised: two children of one key under one parent are very likely one thing, but only a person says so.
const reasonScore = 0.9

// pendingLine is a line the merge is to make for a child.
type pendingLine struct {
	typeNo int
	ctxNo  int64
	sig    []byte
	obj    int64
}

func (p pendingLine) key() keyLine {
	return keyLine{TypeNo: p.typeNo, CtxNo: p.ctxNo, SigHash: hex.EncodeToString(p.sig)}
}

// pairOfChildren are two children of the same type that have one key under the survivor.
type pairOfChildren struct {
	typeNo int
	a, b   int64
}

// Recontext implements duplicates.Ledger.
func (s *Store) Recontext(ctx context.Context, kg graph.KGID, rec duplicates.MergeRecord, rules duplicates.KeyRules) (duplicates.RecontextResult, error) {
	var res duplicates.RecontextResult
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		w, e := beginRecontext(ctx, tx, kg, rec, rules)
		if e != nil || w == nil {
			return e
		}
		made, pairs, e := w.run()
		if e != nil {
			return e
		}
		res.Lines, res.Pairs = len(made), len(pairs)
		list := make([]keyLine, 0, len(made))
		for _, m := range made {
			list = append(list, m.key())
		}
		if _, e := tx.ExecContext(ctx, `UPDATE dup_merge SET moves = $3::jsonb WHERE kg_id = $1 AND absorbed = $2`, kg.String(), rec.Absorbed, jsonText(list)); e != nil {
			return e
		}
		return w.raise(pairs)
	})
	return res, pgconn.DBErr(err, "give the children of a merged object their lines under the survivor")
}

// beginRecontext reads the record of the merge under a lock and the numbers the work needs. It answers nil when there is nothing to do: no such merge, a merge that was split,
// or one that has had its work.
func beginRecontext(ctx context.Context, tx *sql.Tx, kg graph.KGID, rec duplicates.MergeRecord, rules duplicates.KeyRules) (*recontextWork, error) {
	schema, err := schemaOf(ctx, tx, kg)
	if err != nil {
		return nil, err
	}
	var state, survivor string
	var moves []byte
	err = tx.QueryRowContext(ctx, `SELECT state, survivor, moves FROM dup_merge WHERE kg_id = $1 AND absorbed = $2 FOR UPDATE`, kg.String(), rec.Absorbed).Scan(&state, &survivor, &moves)
	if err == sql.ErrNoRows || (err == nil && (state != duplicates.MergeMerged || moves != nil)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sNo, aNo, err := objectNos(ctx, tx, schema, survivor, rec.Absorbed)
	if err != nil {
		return nil, err
	}
	_, top, err := holdersOf(ctx, tx, schema, kg, survivor, sNo)
	if err != nil {
		return nil, err
	}
	w := &recontextWork{ctx: ctx, tx: tx, schema: schema, kg: kg, rec: rec, rules: rules, absorbed: aNo, absorbedRef: rec.Absorbed, survivorRef: top}
	if err := tx.QueryRowContext(ctx, `SELECT obj_no FROM `+pgschema.Qualified(schema, pgschema.TableObject)+` WHERE ref = $1`, top).Scan(&w.survivor); err != nil {
		return nil, err
	}
	return w, nil
}

type recontextWork struct {
	ctx         context.Context
	tx          *sql.Tx
	schema      string
	kg          graph.KGID
	rec         duplicates.MergeRecord
	rules       duplicates.KeyRules
	absorbed    int64
	survivor    int64
	absorbedRef string
	survivorRef string
}

func (w *recontextWork) key() string { return pgschema.Qualified(w.schema, pgschema.TableObjectKey) }

// run finds the lines to make, makes the ones the survivor has no line for and says the pairs of children whose line it has. A line a child has already under the survivor is
// not made again and is no pair.
func (w *recontextWork) run() ([]pendingLine, []pairOfChildren, error) {
	first, err := w.firstContext()
	if err != nil {
		return nil, nil, err
	}
	later, err := w.laterContexts()
	if err != nil {
		return nil, nil, err
	}
	return w.insert(append(first, later...))
}

// types are the types that have lines in the index, found by one probe of the index for each (the index is by type, then context).
func (w *recontextWork) types() ([]int, error) {
	rows, err := w.tx.QueryContext(w.ctx, `WITH RECURSIVE t(n) AS (SELECT min(type_no) FROM `+w.key()+` UNION ALL SELECT (SELECT min(type_no) FROM `+w.key()+` WHERE type_no > t.n) FROM t WHERE t.n IS NOT NULL)
		SELECT n FROM t WHERE n IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// firstContext are the lines whose first context is the absorbed object: the same line under the survivor.
func (w *recontextWork) firstContext() ([]pendingLine, error) {
	types, err := w.types()
	if err != nil {
		return nil, err
	}
	var out []pendingLine
	for _, t := range types {
		rows, err := w.tx.QueryContext(w.ctx, `SELECT sig_hash, obj_no FROM `+w.key()+` WHERE type_no = $1 AND ctx_no = $2`, t, w.absorbed)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			p := pendingLine{typeNo: t, ctxNo: w.survivor}
			if err := rows.Scan(&p.sig, &p.obj); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, p)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// child is an object that was linked to the absorbed object when the merge moved the links, and the link type of the link.
type child struct {
	obj      int64
	typeNo   int
	linkType int
	isSource bool
}

// laterContexts are the lines of the children that had a link to the absorbed object, for the contexts after the first: the line with the absorbed object taken out of its
// signature and the survivor put in (graph.RekeyParent), for each place the link type may have in a key of the type of the child.
func (w *recontextWork) laterContexts() ([]pendingLine, error) {
	kids, err := w.children()
	if err != nil {
		return nil, err
	}
	byObj := map[int64][]child{}
	var ids []int64
	for _, k := range kids {
		if _, seen := byObj[k.obj]; !seen {
			ids = append(ids, k.obj)
		}
		byObj[k.obj] = append(byObj[k.obj], k)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	var out []pendingLine
	for lo := 0; lo < len(ids); lo += 500 {
		batch, err := w.rekeyed(ids[lo:min(lo+500, len(ids))], byObj)
		if err != nil {
			return nil, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

// rekeyed are the lines of a batch of children with the absorbed object taken out of the signature and the survivor put in, for each place the link type has in their keys.
func (w *recontextWork) rekeyed(ids []int64, byObj map[int64][]child) ([]pendingLine, error) {
	rows, err := w.tx.QueryContext(w.ctx, `SELECT type_no, ctx_no, sig_hash, obj_no FROM `+w.key()+` WHERE obj_no = ANY($1::bigint[])`, int64Array(ids))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []pendingLine
	for rows.Next() {
		var l pendingLine
		if err := rows.Scan(&l.typeNo, &l.ctxNo, &l.sig, &l.obj); err != nil {
			return nil, err
		}
		places := map[int]bool{}
		for _, k := range byObj[l.obj] {
			for _, b := range w.rules.Branches(l.typeNo, k.linkType, k.isSource) {
				places[b] = true
			}
		}
		for place := 2; place <= graph.MaxKeyContexts; place++ {
			if places[place] {
				out = append(out, pendingLine{typeNo: l.typeNo, ctxNo: l.ctxNo, sig: graph.RekeyParent(l.sig, place, w.absorbedRef, w.survivorRef), obj: l.obj})
			}
		}
	}
	return out, rows.Err()
}

// children are the objects that had a link to the absorbed object, from the links the merge closed: the link of a child to a parent is closed when the merge moves it to the
// survivor, at the change number of the merge.
func (w *recontextWork) children() ([]child, error) {
	h := pgschema.Qualified(w.schema, pgschema.TableLinkHist)
	o := pgschema.Qualified(w.schema, pgschema.TableObject)
	var out []child
	for _, dir := range []struct {
		q        string
		isSource bool
	}{
		{`SELECT DISTINCT h.src, o.type_no, h.type_no FROM ` + h + ` h JOIN ` + o + ` o ON o.obj_no = h.src WHERE h.dst = $1 AND h.seq_to = $2`, true},
		{`SELECT DISTINCT h.dst, o.type_no, h.type_no FROM ` + h + ` h JOIN ` + o + ` o ON o.obj_no = h.dst WHERE h.src = $1 AND h.seq_to = $2`, false},
	} {
		rows, err := w.tx.QueryContext(w.ctx, dir.q, w.absorbed, w.rec.MergeSeq)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			c := child{isSource: dir.isSource}
			if err := rows.Scan(&c.obj, &c.typeNo, &c.linkType); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out = append(out, c)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// insert makes the lines the index has no line for. A line that is there with the same object is the work of an earlier call. A line of another live object is a pair.
func (w *recontextWork) insert(lines []pendingLine) ([]pendingLine, []pairOfChildren, error) {
	var made []pendingLine
	var pairs []pairOfChildren
	seen := map[string]bool{}
	for lo := 0; lo < len(lines); lo += 500 {
		batch := lines[lo:min(lo+500, len(lines))]
		var ts, ctxs, objs []int64
		var sigs [][]byte
		for _, l := range batch {
			ts, ctxs, objs, sigs = append(ts, int64(l.typeNo)), append(ctxs, l.ctxNo), append(objs, l.obj), append(sigs, l.sig)
		}
		got, err := w.tx.QueryContext(w.ctx, `INSERT INTO `+w.key()+` (type_no, ctx_no, sig_hash, obj_no, bound_seq, sig)
			SELECT u.t, u.c, u.s, u.o, $1, NULL FROM unnest($2::bigint[], $3::bigint[], $4::bytea[], $5::bigint[]) AS u(t, c, s, o)
			ON CONFLICT (type_no, ctx_no, sig_hash) DO NOTHING RETURNING type_no, ctx_no, encode(sig_hash, 'hex')`, w.rec.MergeSeq, int64Array(ts), int64Array(ctxs), byteaArray(sigs), int64Array(objs))
		if err != nil {
			return nil, nil, err
		}
		inserted := map[keyLine]bool{}
		for got.Next() {
			var k keyLine
			if err := got.Scan(&k.TypeNo, &k.CtxNo, &k.SigHash); err != nil {
				_ = got.Close()
				return nil, nil, err
			}
			inserted[k] = true
		}
		if err := got.Err(); err != nil {
			return nil, nil, err
		}
		_ = got.Close()
		for _, l := range batch {
			if inserted[l.key()] {
				made = append(made, l)
				continue
			}
			p, ok, err := w.clash(l)
			if err != nil {
				return nil, nil, err
			}
			if ok && !seen[pairKey(p)] {
				seen[pairKey(p)] = true
				pairs = append(pairs, p)
			}
		}
	}
	return made, pairs, nil
}

func pairKey(p pairOfChildren) string {
	return string(rune(p.typeNo)) + "/" + string(rune(p.a)) + "/" + string(rune(p.b))
}

// clash says whether the line that is there belongs to another live object than the child, and the pair they make.
func (w *recontextWork) clash(l pendingLine) (pairOfChildren, bool, error) {
	var other int64
	var live bool
	err := w.tx.QueryRowContext(w.ctx, `SELECT k.obj_no, o.retired_seq IS NULL FROM `+w.key()+` k JOIN `+pgschema.Qualified(w.schema, pgschema.TableObject)+` o ON o.obj_no = k.obj_no
		WHERE k.type_no = $1 AND k.ctx_no = $2 AND k.sig_hash = $3`, l.typeNo, l.ctxNo, l.sig).Scan(&other, &live)
	if err == sql.ErrNoRows || (err == nil && (other == l.obj || !live)) {
		return pairOfChildren{}, false, nil
	}
	if err != nil {
		return pairOfChildren{}, false, err
	}
	a, b := min(l.obj, other), max(l.obj, other)
	return pairOfChildren{typeNo: l.typeNo, a: a, b: b}, true, nil
}

// raise writes the pairs as open candidates with the reason; a pair that has a candidate gets the reason and keeps its state, a decision of a person stays.
func (w *recontextWork) raise(pairs []pairOfChildren) error {
	reason := jsonText([]evidenceJSON{{Name: duplicates.EvidenceSameKeyUnderMergedParents}})
	for _, p := range pairs {
		typeID, ok := w.rules.TypeID(p.typeNo)
		if !ok {
			continue
		}
		var ra, rb string
		q := `SELECT ref FROM ` + pgschema.Qualified(w.schema, pgschema.TableObject) + ` WHERE obj_no = $1`
		if err := w.tx.QueryRowContext(w.ctx, q, p.a).Scan(&ra); err != nil {
			return err
		}
		if err := w.tx.QueryRowContext(w.ctx, q, p.b).Scan(&rb); err != nil {
			return err
		}
		a, errA := kernel.ParseID[graph.ObjectKind](ra)
		b, errB := kernel.ParseID[graph.ObjectKind](rb)
		if errA != nil || errB != nil {
			continue
		}
		a, b = duplicates.Pair(a, b)
		if _, err := w.tx.ExecContext(w.ctx, `INSERT INTO dup_candidate (kg_id, `+candidateColumns+`) VALUES ($1, $2, $3, $4, $5, 'possibly_same', $6, $7::jsonb, '[]', $8, $8, 'open', '', NULL)
			ON CONFLICT (kg_id, candidate_id) DO UPDATE SET
				evidence = CASE WHEN dup_candidate.evidence @> $7::jsonb THEN dup_candidate.evidence ELSE dup_candidate.evidence || $7::jsonb END,
				state = CASE WHEN dup_candidate.state = 'stale' THEN 'open' ELSE dup_candidate.state END,
				stale_at = CASE WHEN dup_candidate.state = 'stale' THEN NULL ELSE dup_candidate.stale_at END`,
			w.kg.String(), duplicates.CandidateID(typeID, a, b), typeID, a.String(), b.String(), reasonScore, reason, w.rec.MergeSeq); err != nil {
			return err
		}
	}
	return nil
}

// dropMoves takes away the lines a merge made for the children, as a split does. It does the same again without harm.
func dropMoves(ctx context.Context, tx *sql.Tx, schema string, raw []byte) error {
	if raw == nil {
		return nil
	}
	var lines []keyLine
	if err := json.Unmarshal(raw, &lines); err != nil {
		return err
	}
	for _, l := range lines {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+pgschema.Qualified(schema, pgschema.TableObjectKey)+` WHERE type_no = $1 AND ctx_no = $2 AND sig_hash = decode($3, 'hex')`, l.TypeNo, l.CtxNo, l.SigHash); err != nil {
			return err
		}
	}
	return nil
}

// int64Array is the text of an array of numbers as a statement takes it with a cast (::bigint[]).
func int64Array(list []int64) string {
	parts := make([]string, len(list))
	for i, n := range list {
		parts[i] = strconv.FormatInt(n, 10)
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// byteaArray is the text of an array of byte strings as a statement takes it with a cast (::bytea[]), each in the hexadecimal form.
func byteaArray(list [][]byte) string {
	parts := make([]string, len(list))
	for i, b := range list {
		parts[i] = `"\\x` + hex.EncodeToString(b) + `"`
	}
	return "{" + strings.Join(parts, ",") + "}"
}
