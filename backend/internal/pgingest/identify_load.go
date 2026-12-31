package pgingest

import (
	"context"
	"database/sql"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The first phases of the identification put the keys of the records in the computation: the records of the run get the ones whose
// references are not solved, the keys the receiving made are copied, and Go makes the keys of the records that have none.

const (
	whyUnresolved = pgschema.CalcWhyUnresolved
	roleIdentity  = pgschema.RefRoleIdentity
)

// seed adds the records whose references are not solved to the records of the run, a range of the list of them at a time. A record
// that is in the run already (it changed, or it is closed) stays as the comparison made it. A record whose cells were kept under
// another declaration than the dataset has now is left out: it is not read by a declaration it was not made by, and the solved
// references of it are not touched (ADR-0108).
func (r *identRun) seed(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	ref := r.t(pgschema.TableRecordRef)
	var end struct {
		src, ds sql.NullInt64
		key     sql.NullString
	}
	// a reference that waits for a source that is not collected and that the run cannot resolve is not a starting record (ADR-0218)
	notDormant := ""
	if dormant := r.dormantRef("x"); dormant != "" {
		notDormant = " AND NOT " + dormant
	}
	// nor is one that waits for a key that no end gives: the run that gives one reads the records that wait for it (ADR-0234)
	if waiting := r.waitingKey("x"); waiting != "" {
		notDormant += " AND NOT " + waiting
	}
	endQuery := "SELECT x.src_no, x.dataset_no, x.key FROM " + ref + " x WHERE x.state <> " + strconv.Itoa(int(pgschema.RefResolved)) + notDormant +
		" AND (x.src_no, x.dataset_no, x.key) > ($1, $2, $3) ORDER BY x.src_no, x.dataset_no, x.key OFFSET $4 LIMIT 1"
	r.saw(tx, "seed end", endQuery, st.Cur, st.Cur2, st.CurKey, st.Size)
	err := tx.QueryRowContext(ctx, endQuery, st.Cur, st.Cur2, st.CurKey, st.Size).Scan(&end.src, &end.ds, &end.key)
	last := isNoRows(err)
	if err != nil && !last {
		return dbErr(err, "find the end of the unit")
	}
	cond := "(src_no, dataset_no, key) > ($1, $2, $3)"
	args := []any{st.Cur, st.Cur2, st.CurKey}
	if !last {
		cond += " AND (src_no, dataset_no, key) <= ($4, $5, $6)"
		args = append(args, end.src.Int64, end.ds.Int64, end.key.String)
	}
	raw, rec := r.t(pgschema.TableRawRecord), r.t(pgschema.TableCalcRecord)
	open := "state <> " + strconv.Itoa(int(pgschema.RefResolved))
	srcs := r.planSources()
	if err := r.countDormant(ctx, tx, ref, srcs, cond, args); err != nil {
		return err
	}
	n, err := r.exec(ctx, tx, "add the records that are not solved", "WITH u AS (SELECT DISTINCT src_no, dataset_no, key FROM "+ref+" x WHERE "+open+notDormant+
		" AND src_no = ANY("+srcs+") AND "+cond+") INSERT INTO "+rec+" (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) "+
		"SELECT w.src_no, w.dataset_no, w.key, w.fields, w.raw_hash, w.decl_rev, w.opened_seq, w.fate, "+strconv.Itoa(int(whyUnresolved))+
		" FROM u JOIN "+raw+" w ON w.src_no = u.src_no AND w.dataset_no = u.dataset_no AND w.key = u.key JOIN "+pgschema.TableSourceDataset+
		" d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev ON CONFLICT (src_no, dataset_no, key) DO NOTHING", args...)
	if err != nil {
		return err
	}
	st.Counts.Seeded += n
	// the records of a source whose plan is not given are not looked at: they are told, so that they are not lost without a word
	left, err := r.scanInt(ctx, tx, "count the records of the sources that have no plan", "SELECT count(*) FROM (SELECT DISTINCT src_no, dataset_no, key FROM "+ref+
		" WHERE "+open+" AND NOT src_no = ANY("+srcs+") AND "+cond+") x", args...)
	if err != nil {
		return err
	}
	st.Counts.Left += int(left)
	if last && st.Full {
		st.Phase, st.Cur, st.Cur2, st.CurKey = phaseSeedAll, -1, -1, ""
		return nil
	}
	if last {
		return r.endSeed(ctx, tx)
	}
	st.Cur, st.Cur2, st.CurKey = end.src.Int64, end.ds.Int64, end.key.String
	return nil
}

// countDormant counts, by reference (ingest.WaitingRef.Key), the records of the range of a unit whose unresolved references wait for a source that is not
// collected and that the run cannot resolve: they are not made records of the run, and a report says how many wait (ADR-0218).
func (r *identRun) countDormant(ctx context.Context, tx *sql.Tx, ref, srcs, cond string, args []any) error {
	dormant := r.dormantRef("x")
	if dormant == "" {
		return nil
	}
	// only the records of the run's own source: a report counts its run's range (ADR-0265)
	dormant = "x.src_no = " + strconv.FormatInt(r.srcNo, 10) + " AND " + dormant
	// a record that the run received again is a record of the run: its wait is set aside and counted by the computation, so it is not counted here as well (ADR-0264 decision 2)
	query := "SELECT x.src_no, (x.role IN (" + strconv.Itoa(int(pgschema.RefRoleLinkFrom)) + ", " + strconv.Itoa(int(pgschema.RefRoleLinkTo)) + ")), x.def_no, " +
		"count(DISTINCT (x.dataset_no, x.key)) FROM " + ref + " x WHERE " + dormant + " AND x.src_no = ANY(" + srcs + ") AND " + strings.ReplaceAll(cond, "(src_no,", "(x.src_no,") +
		" AND NOT EXISTS (SELECT 1 FROM " + r.t(pgschema.TableCalcRecord) + " y WHERE y.src_no = x.src_no AND y.dataset_no = x.dataset_no AND y.key = x.key) GROUP BY 1, 2, 3"
	r.saw(tx, "count the records that wait", query, args...)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return dbErr(err, "count the records that wait for a source that is not collected")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var src, def, n int64
		var link bool
		if err := rows.Scan(&src, &link, &def, &n); err != nil {
			return dbErr(err, "read the records that wait")
		}
		if r.st.DormantCounts == nil {
			r.st.DormantCounts = map[string]int{}
		}
		r.st.DormantCounts[ingest.WaitingRef{SrcNo: src, Def: int(def), Link: link}.Key()] += int(n)
	}
	return dbErr(rows.Err(), "read the records that wait")
}

// endSeed moves on to the keys once the records of the run are all in.
func (r *identRun) endSeed(ctx context.Context, tx *sql.Tx) error {
	r.st.Phase, r.st.Cur, r.st.Cur2, r.st.CurKey = phaseKeys, 0, 0, ""
	// the receiving wrote the rows of the run a moment ago and the server has not measured them: a plan made without it joins the
	// whole of one side with the whole of the other for each unit
	if err := r.analyze(ctx, tx, pgschema.TableCalcRecord); err != nil {
		return err
	}
	return r.analyzeStage(ctx, tx)
}

// endRebuild is the end of the keys Go makes: the marking comes next, and after it (when it added records, after their keys) the first round.
func (r *identRun) endRebuild(ctx context.Context, tx *sql.Tx) error {
	if r.st.Marked {
		return r.toSlot(ctx, tx)
	}
	r.st.Phase, r.st.Cur, r.st.Cur2 = phaseGone, 0, r.st.MaxRid
	if len(r.st.Decisions)+len(r.st.Withdrawn) > 0 {
		r.st.Phase = phasePlaces
	}
	return r.analyze(ctx, tx, pgschema.TableCalcRecord, pgschema.TableCalcKey)
}

// toSlot begins the first round.
func (r *identRun) toSlot(ctx context.Context, tx *sql.Tx) error {
	r.st.Phase, r.st.Cur, r.st.Cur2, r.st.Round, r.st.Turn = phaseSlot, 0, 0, 1, 0
	return r.analyze(ctx, tx, pgschema.TableCalcRecord, pgschema.TableCalcKey, pgschema.TableCalcEnd, pgschema.TableCalcClaim)
}

// seedAll adds every open record of the sources whose plan was given, kept under the declaration its dataset has now, to the records of the
// run, a range of the raw records at a time (the identification of everything, ADR-0130): they are identified again from their cells as the
// records whose references are not solved are, and a record that is in the run already stays as the comparison made it. The end of a unit is
// found by the key of the raw records (Size of them on from the place), so a unit reads its range and the whole step reads the raw records
// once: what it reads goes with the records and not with their square.
func (r *identRun) seedAll(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	raw := r.t(pgschema.TableRawRecord)
	var end struct {
		src, ds sql.NullInt64
		key     sql.NullString
	}
	endQuery := "SELECT src_no, dataset_no, key FROM " + raw + " WHERE (src_no, dataset_no, key) > ($1, $2, $3) ORDER BY src_no, dataset_no, key OFFSET $4 LIMIT 1"
	r.saw(tx, "seed all end", endQuery, st.Cur, st.Cur2, st.CurKey, st.Size)
	err := tx.QueryRowContext(ctx, endQuery, st.Cur, st.Cur2, st.CurKey, st.Size).Scan(&end.src, &end.ds, &end.key)
	last := isNoRows(err)
	if err != nil && !last {
		return dbErr(err, "find the end of the unit")
	}
	cond, args := "(w.src_no, w.dataset_no, w.key) > ($1, $2, $3)", []any{st.Cur, st.Cur2, st.CurKey}
	if !last {
		cond += " AND (w.src_no, w.dataset_no, w.key) <= ($4, $5, $6)"
		args = append(args, end.src.Int64, end.ds.Int64, end.key.String)
	}
	n, err := r.exec(ctx, tx, "add every open record", "INSERT INTO "+r.t(pgschema.TableCalcRecord)+" (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) "+
		"SELECT w.src_no, w.dataset_no, w.key, w.fields, w.raw_hash, w.decl_rev, w.opened_seq, w.fate, "+strconv.Itoa(int(whyUnresolved))+" FROM "+raw+" w JOIN "+
		pgschema.TableSourceDataset+" d ON d.dataset_no = w.dataset_no AND d.decl_rev = w.decl_rev WHERE w.src_no = ANY("+r.planSources()+") AND "+cond+
		" ON CONFLICT (src_no, dataset_no, key) DO NOTHING", args...)
	if err != nil {
		return err
	}
	st.Counts.Everything += n
	if last {
		return r.endSeed(ctx, tx)
	}
	st.Cur, st.Cur2, st.CurKey = end.src.Int64, end.ds.Int64, end.key.String
	return nil
}

// copyKeys copies the keys, the ends and the claims of the rows received that a record of the run was made of, a range of the pages
// of a dataset at a time. The rows received are read by the range of their pages (their index is a BRIN, which is how they were put
// in) and met with the records of the run by the place of the row (ADR-0108).
func (r *identRun) copyKeys(ctx context.Context, tx *sql.Tx) error {
	st := r.st
	if int(st.Cur) >= len(st.Datasets) {
		return r.endKeys(ctx, tx)
	}
	d := st.Datasets[st.Cur]
	hi := st.Cur2 + int64(st.Pages)
	src := strconv.FormatInt(r.srcNo, 10)
	// each row received finds the record made of it by one probe of the index of the places of the rows
	join := scan("x.rid", r.t(pgschema.TableCalcRecord), "c", "x.src_no = "+src+" AND x.dataset_no = k.dataset_no AND x.page = k.page AND x.row_no = k.row_no") +
		" WHERE k.dataset_no = $1 AND k.page >= $2 AND k.page < $3"
	part := func(table string) string { return r.t(pgschema.SourcePartition(table, r.srcNo)) }
	steps := []struct{ what, query string }{
		{"copy the keys", "INSERT INTO " + r.t(pgschema.TableCalcKey) + " (rid, feed_no, key_ord, type_no, sig_hash, cand_ref, anc_types, anc_sigs, held) " +
			"SELECT c.rid, k.feed_no, k.key_ord, k.type_no, k.sig_hash, k.cand_ref, k.anc_types, k.anc_sigs, k.held FROM " + part(pgschema.TableStageKey) + " k" + join},
		{"copy the ends", "INSERT INTO " + r.t(pgschema.TableCalcEnd) + " (rid, def_no, side, lookup_hash, held) " +
			"SELECT c.rid, k.def_no, k.side, k.lookup_hash, k.held FROM " + part(pgschema.TableStageEnd) + " k" + join},
		{"copy the claims", "INSERT INTO " + r.t(pgschema.TableCalcClaim) + " (rid, scheme_no, feed_no, value_hash, value, held) " +
			"SELECT c.rid, k.scheme_no, k.feed_no, k.value_hash, k.value, k.held FROM " + part(pgschema.TableStageClaim) + " k" + join},
	}
	for _, s := range steps {
		if _, err := r.exec(ctx, tx, s.what, s.query, d.DatasetNo, st.Cur2, hi); err != nil {
			return err
		}
	}
	if hi >= int64(d.Pages) {
		st.Cur, st.Cur2 = st.Cur+1, 0
	} else {
		st.Cur2 = hi
	}
	return nil
}

// endKeys is the end of the copy: the records are all in, so the largest number of one fixes the range the later phases go through.
func (r *identRun) endKeys(ctx context.Context, tx *sql.Tx) error {
	max, err := r.scanInt(ctx, tx, "read the last record", "SELECT max(rid) FROM "+r.t(pgschema.TableCalcRecord))
	if err != nil {
		return err
	}
	st := r.st
	st.MaxRid, st.Cur, st.Cur2, st.Phase = max, 0, 0, phaseRebuild
	return nil
}

// notIdentified says that a record of the computation takes no part in the identification: the comparison closed it (its wait for the
// absence is up) or let it go (its wait for the rule that filters it is up), which is to say that it no longer holds up an object. It
// makes no object and binds no key; what its object loses of it is the work of the steps after this one (ADR-0108). The record that
// repeats a key is not one of them: the later row of the key is the record, and it is identified as any record is, as the code that
// was there did.
func notIdentified(alias string) string {
	return alias + "." + pgschema.ColWhy + " IN (" + strconv.Itoa(int(pgschema.CalcWhyClosed)) + ", " + strconv.Itoa(int(pgschema.CalcWhyReleased)) + ")"
}

// RebuildPage gives the records of the unit that have no key: see ingest.Identifier. They are the records that were not read from the
// rows received (the ones whose references were not solved, the ones shown again, the ones whose repeating began or ended), since the
// keys, the ends and the claims of a row received are copied with it, whether it gave any or not; and a record that takes no part in
// the identification is not one of them.
func (s *Store) RebuildPage(ctx context.Context, lease ingest.RunLease) (ingest.RebuildPage, error) {
	page := ingest.RebuildPage{}
	err := s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		r, err := s.loadIdent(ctx, tx, lease)
		if err != nil {
			return err
		}
		if r.st.Phase != phaseRebuild {
			return kernel.Errorf(ingest.CodeRunStage, "the identification of the run %d is at %s, not at the keys of Go", lease.No, r.st.Phase)
		}
		page.Unit = int(r.st.Cur)
		query := "SELECT c.rid, c.src_no, d.dataset_id, c.key, c.fields FROM " + r.t(pgschema.TableCalcRecord) + " c JOIN " +
			pgschema.TableSourceDataset + " d ON d.dataset_no = c.dataset_no AND d.decl_rev = c.decl_rev WHERE c.rid > $1 AND c.rid <= $2 AND c.fields IS NOT NULL AND c.page IS NULL AND NOT " + notIdentified("c") +
			" ORDER BY c.rid"
		r.saw(tx, "read the records that have no key", query, r.st.Cur, r.st.Cur+int64(r.st.Size))
		rows, err := tx.QueryContext(ctx, query, r.st.Cur, r.st.Cur+int64(r.st.Size))
		if err != nil {
			return dbErr(err, "read the records that have no key")
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var row ingest.RebuildRow
			var cells string
			if err := rows.Scan(&row.Rid, &row.SrcNo, &row.Dataset, &row.Key, &cells); err != nil {
				return dbErr(err, "read a record")
			}
			if row.Fields, err = parseTextArray(cells); err != nil {
				return err
			}
			page.Rows = append(page.Rows, row)
		}
		return dbErr(rows.Err(), "read the records that have no key")
	})
	return page, err
}

// PutRebuilt takes the keys Go made and moves to the next unit: see ingest.Identifier.
func (s *Store) PutRebuilt(ctx context.Context, lease ingest.RunLease, unit int, rows []ingest.RebuiltRow) error {
	return s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		r, err := s.loadIdent(ctx, tx, lease)
		if err != nil {
			return err
		}
		st := r.st
		if st.Phase != phaseRebuild || int(st.Cur) != unit {
			return kernel.Errorf(ingest.CodeRunStage, "the run %d is at %s %d, not at the unit %d of the keys of Go", lease.No, st.Phase, st.Cur, unit)
		}
		if err := r.putKeys(ctx, tx, rows); err != nil {
			return err
		}
		if err := r.putRechecked(ctx, tx, rows); err != nil {
			return err
		}
		skipped, err := r.scanInt(ctx, tx, "count the records left out", "SELECT count(*) FROM "+r.t(pgschema.TableCalcRecord)+" c JOIN "+pgschema.TableSourceDataset+
			" d ON d.dataset_no = c.dataset_no WHERE c.rid > $1 AND c.rid <= $2 AND c.fields IS NOT NULL AND ("+notIdentified("c")+" OR (d.decl_rev <> c.decl_rev AND c.why <> "+
			strconv.Itoa(int(pgschema.CalcWhyNew))+" AND c.why <> "+strconv.Itoa(int(pgschema.CalcWhyChanged))+"))", st.Cur, st.Cur+int64(st.Size))
		if err != nil {
			return err
		}
		st.Counts.Skipped += int(skipped)
		st.Counts.Rebuilt += len(rows)
		st.Cur += int64(st.Size)
		if st.Cur >= st.MaxRid {
			if err := r.endRebuild(ctx, tx); err != nil {
				return err
			}
		}
		return writeIdent(ctx, tx, lease, st, false)
	})
}

// identCopies are the rows of the keys, the ends and the claims Go made for a unit. A COPY is one at a time on a connection, so the
// rows of a unit (bounded by its size) are kept and sent table by table.
type identCopies struct {
	schema map[string]int
	keys   [][]any
	ends   [][]any
	claims [][]any
}

var (
	identKeyCols = []string{pgschema.ColRid, pgschema.ColFeedNo, pgschema.ColKeyOrd, pgschema.ColTypeNo, pgschema.ColSigHash,
		pgschema.ColCandRef, pgschema.ColAncTypes, pgschema.ColAncSigs, pgschema.ColHeld}
	identEndCols   = []string{pgschema.ColRid, pgschema.ColDefNo, pgschema.ColSide, pgschema.ColLookupHash, pgschema.ColHeld}
	identClaimCols = []string{pgschema.ColRid, pgschema.ColSchemeNo, pgschema.ColFeedNo, pgschema.ColValueHash, pgschema.ColValue, pgschema.ColHeld}
)

// identSend copies the rows kept into a table, if there are any.
func identSend(ctx context.Context, tx *sql.Tx, sp pgschema.Space, table string, cols []string, rows [][]any) error {
	if len(rows) == 0 {
		return nil
	}
	cp, err := openCopyTable(ctx, tx, sp, table, cols)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if err := cp.add(row...); err != nil {
			return err
		}
	}
	return cp.finish()
}

// flush sends the keys, then the ends, then the claims.
func (c *identCopies) flush(ctx context.Context, tx *sql.Tx, sp pgschema.Space) error {
	if err := identSend(ctx, tx, sp, pgschema.TableCalcKey, identKeyCols, c.keys); err != nil {
		return err
	}
	if err := identSend(ctx, tx, sp, pgschema.TableCalcEnd, identEndCols, c.ends); err != nil {
		return err
	}
	return identSend(ctx, tx, sp, pgschema.TableCalcClaim, identClaimCols, c.claims)
}

// addKey sends a key with the types and signatures of its parents.
func (c *identCopies) addKey(rid int64, k ingest.StageKey, parents []ingest.StageParent) error {
	types, sigs := ingest.AncestorArrays(parents)
	var cand, at, as any
	if k.Cand != "" {
		cand = k.Cand
	}
	if len(types) > 0 {
		at, as = smallArray(types), bytesArray(sigs)
	}
	c.keys = append(c.keys, []any{rid, int64(k.Feed), int64(k.Ord), int64(k.TypeNo), k.SigHash[:], cand, at, as, k.Held})
	return nil
}

func (c *identCopies) addEnd(rid int64, e ingest.StageEnd) error {
	side := pgschema.RefRoleLinkFrom
	if e.Side == "to" {
		side = pgschema.RefRoleLinkTo
	}
	c.ends = append(c.ends, []any{rid, int64(e.Def), int64(side), e.LookupHash[:], e.Held})
	return nil
}

func (c *identCopies) addClaim(rid int64, cl ingest.StageClaim) error {
	scheme, ok := c.schema[cl.Scheme]
	if !ok {
		return kernel.Errorf(kernel.CodeInvalidValue, "the identifier scheme %q has no number", cl.Scheme)
	}
	c.claims = append(c.claims, []any{rid, int64(scheme), int64(cl.Feed), cl.ValueHash[:], cl.Value, cl.Held})
	return nil
}

// putKeys writes the keys, the ends and the claims Go made, by COPY.
func (r *identRun) putKeys(ctx context.Context, tx *sql.Tx, rows []ingest.RebuiltRow) error {
	c := &identCopies{schema: r.st.Schemes}
	for _, row := range rows {
		parents := map[[2]int][]ingest.StageParent{}
		for _, p := range row.Parents {
			parents[[2]int{p.Feed, p.Ord}] = append(parents[[2]int{p.Feed, p.Ord}], p)
		}
		if err := c.addRow(row, parents); err != nil {
			return err
		}
	}
	return c.flush(ctx, tx, r.sp)
}

func (c *identCopies) addRow(row ingest.RebuiltRow, parents map[[2]int][]ingest.StageParent) error {
	for _, k := range row.Keys {
		if err := c.addKey(row.Rid, k, parents[[2]int{k.Feed, k.Ord}]); err != nil {
			return err
		}
	}
	for _, e := range row.Ends {
		if err := c.addEnd(row.Rid, e); err != nil {
			return err
		}
	}
	for _, cl := range row.Claims {
		if err := c.addClaim(row.Rid, cl); err != nil {
			return err
		}
	}
	return nil
}

// parseTextArray reads the text form of an array of text that the database gives.
func parseTextArray(text string) ([]string, error) {
	if len(text) < 2 || text[0] != '{' || text[len(text)-1] != '}' {
		return nil, kernel.Errorf(kernel.CodeInternal, "the cells of a record are not an array: %q", text)
	}
	body := text[1 : len(text)-1]
	out := []string{}
	for i := 0; i < len(body); {
		if body[i] == '"' {
			var b strings.Builder
			i++
			for ; i < len(body) && body[i] != '"'; i++ {
				if body[i] == '\\' && i+1 < len(body) {
					i++
				}
				b.WriteByte(body[i])
			}
			out = append(out, b.String())
			i += 2
			continue
		}
		j := strings.IndexByte(body[i:], ',')
		if j < 0 {
			j = len(body) - i
		}
		cell := body[i : i+j]
		if cell == "NULL" {
			cell = ""
		}
		out = append(out, cell)
		i += j + 1
	}
	return out, nil
}
