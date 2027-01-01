package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The records whose cells cannot be read (ADR-0266 decision 8): the ones kept under another declaration than their dataset has now, and the ones of a source whose plan
// is not given. They take part in the identification with the copy of their keys (record_key), so that what shares a key with them is judged with them. One that has no
// copy cannot be computed: it stays out of the run, and the object it is under is left as it is (identify_gone.go unreadSQL, fixedSQL).

// keptRev is the revision of a record of the run that takes part with the copy of its keys. No dataset has it, so every step reads the record as one kept under another
// declaration: its cells are not read, and what it said before stays unless the identification said it anew. The links it made are the ones of a record the run does not
// read (keptOut).
const keptRev = "-1"

// keptOut is the condition that the record of the run of the row alias is read by the run. The links of one that is not are judged as if it were not in the run.
func keptOut(alias string) string {
	return alias + "." + pgschema.ColDeclRev + " <> " + keptRev
}

// keptFeeds adds to the feeds the ones of the sources of the KG whose plan is not given, as the last run of the source that went through had them: the copy of the keys of
// their records is read by these. A source that has no such run has no copy either.
func (st *identState) keptFeeds(ctx context.Context, tx *sql.Tx, kg string) error {
	var given []string
	for _, f := range st.Feeds {
		given = append(given, strconv.FormatInt(f.SrcNo, 10))
	}
	rows, err := tx.QueryContext(ctx, "SELECT s.src_no, r.feeds FROM "+pgschema.TableSourceState+" s CROSS JOIN LATERAL (SELECT x.counts #> '{identify,feeds}' AS feeds FROM "+
		pgschema.TableSyncRun+" x WHERE x.src_no = s.src_no AND x.stage = '"+string(ingest.RunSucceeded)+"' AND x.counts ? 'identify' ORDER BY x.run_no DESC LIMIT 1) r "+
		"WHERE s.kg_id = $1 AND NOT s.src_no = ANY($2::text::int[]) ORDER BY s.src_no", kg, textArray(given))
	if err != nil {
		return dbErr(err, "read the feeds of the sources that have no plan")
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var src int64
		var text []byte
		if err := rows.Scan(&src, &text); err != nil {
			return dbErr(err, "read the feeds of a source that has no plan")
		}
		if err := st.keepFeeds(src, text); err != nil {
			return err
		}
	}
	return dbErr(rows.Err(), "read the feeds of the sources that have no plan")
}

// keepFeeds adds the feeds of the source src among the ones a run of it had (text).
func (st *identState) keepFeeds(src int64, text []byte) error {
	var feeds []ingest.IdentifyFeed
	if len(text) > 0 {
		if err := json.Unmarshal(text, &feeds); err != nil {
			return kernel.Wrap(kernel.CodeInternal, err, "read the feeds a run had")
		}
	}
	own := slices.DeleteFunc(feeds, func(f ingest.IdentifyFeed) bool { return f.SrcNo != src })
	if len(own) > 0 {
		st.Feeds = append(st.Feeds, own...)
		st.KeptSources = append(st.KeptSources, src)
	}
	return nil
}

// sourcesSQL is the sources of the feeds that keep says to, as the literal of an array of their numbers.
func (r *identRun) sourcesSQL(keep func(src int64) bool) string {
	var nos []string
	for _, f := range r.st.Feeds {
		if s := strconv.FormatInt(f.SrcNo, 10); keep(f.SrcNo) && !slices.Contains(nos, s) {
			nos = append(nos, s)
		}
	}
	slices.Sort(nos)
	return "'{" + strings.Join(nos, ",") + "}'::int[]"
}

// planSources is the sources whose plan was given: the records of theirs can be read.
func (r *identRun) planSources() string {
	return r.sourcesSQL(func(src int64) bool { return !slices.Contains(r.st.KeptSources, src) })
}

// keySources is the sources whose records may take part: the ones whose plan was given and the ones whose keys are kept.
func (r *identRun) keySources() string {
	return r.sourcesSQL(func(int64) bool { return true })
}

// addedSQL ends a statement that has the CTEs of addRecords: how many records were added, and how many of them take part with the copy of their keys.
const addedSQL = " SELECT count(*), count(*) FILTER (WHERE " + pgschema.ColDeclRev + " = " + keptRev + ") FROM ins"

// addRecords are the CTEs that make records of the run of the raw records (alias w) that from gives and that meet where: ins, the records added, and kk, the copy of the
// keys of the ones that cannot be read, which is looked for only for those. One that cannot be read and has no copy is not added.
func (r *identRun) addRecords(from, where string) string {
	readable := "ds.decl_rev = w.decl_rev"
	if len(r.st.KeptSources) > 0 {
		readable += " AND w.src_no = ANY(" + r.planSources() + ")"
	}
	rkey := r.t(pgschema.TableRecordKey)
	cols := "feed_no, key_ord, type_no, sig_hash, cand_ref, anc_types, anc_sigs"
	return "ins AS (INSERT INTO " + r.t(pgschema.TableCalcRecord) + " (src_no, dataset_no, key, fields, raw_hash, decl_rev, opened_seq, fate, why) " +
		"SELECT w.src_no, w.dataset_no, w.key, w.fields, w.raw_hash, CASE WHEN " + readable + " THEN w.decl_rev ELSE " + keptRev + " END, w.opened_seq, w.fate, " +
		strconv.Itoa(int(whyUnresolved)) + " FROM " + from + " JOIN " + pgschema.TableSourceDataset + " ds ON ds.dataset_no = w.dataset_no WHERE " + where +
		" AND CASE WHEN " + readable + " THEN true ELSE (SELECT true FROM " + rkey + " x WHERE x.src_no = w.src_no AND x.dataset_no = w.dataset_no AND x.key = w.key LIMIT 1) " +
		"IS NOT NULL END ON CONFLICT (src_no, dataset_no, key) DO NOTHING RETURNING rid, src_no, dataset_no, key, decl_rev), " +
		"kk AS (INSERT INTO " + r.t(pgschema.TableCalcKey) + " (rid, " + cols + ", held) SELECT ins.rid, k.*, false FROM ins CROSS JOIN LATERAL (SELECT " + cols +
		" FROM " + rkey + " x WHERE x.src_no = ins.src_no AND x.dataset_no = ins.dataset_no AND x.key = ins.key OFFSET 0) k WHERE ins.decl_rev = " + keptRev + ")"
}

// added runs a statement that ends in addedSQL and says how many records it added.
func (r *identRun) added(ctx context.Context, tx *sql.Tx, what, query string, args ...any) (int, error) {
	n, kept, err := r.scanTwo(ctx, tx, what, query, args...)
	r.st.Kept += kept
	return n, err
}
