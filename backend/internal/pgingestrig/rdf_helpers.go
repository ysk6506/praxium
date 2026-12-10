package pgingestrig

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"sort"
	"strings"
	"time"
)

// rdfT0 is the time of the first run of a test; the runs after it are some hours later.
var RdfT0 = time.Date(2031, 1, 1, 0, 0, 0, 0, time.UTC)

// rdfSetup is a KG with the source of the test plan put to it.
type RdfSetup struct {
	E    *PgiEnv
	Kg   graph.KG
	Plan *ingest.Plan
	Ref  pgingest.SourceRef
}

// rdfNew is a database with the first KG of the tests and the source of the plan put to it: a copy of a template made once
// for the plan's source and datasets (ADR-0120), as pgiOpen, kg(t, 1) and attach would leave it.
func RdfNew(t TB, plan *ingest.Plan) *RdfSetup {
	t.Helper()
	PgiParallel(t)
	datasets := PgiDatasets(plan)
	then := func(dsn string) error {
		pool, err := pgconn.Open(context.Background(), pgconn.Config{DSN: dsn})
		if err != nil {
			return err
		}
		_, err = pgingest.New(pool).AttachSource(context.Background(), PgiKG(t, 1).ID, plan.Source.ID, datasets)
		if cerr := pool.Close(); err == nil {
			err = cerr
		}
		return err
	}
	dsn, kg := pgstore.NewTestDatabaseWithKG(t, true, PgiKG(t, 1), "pgingest AttachSource "+plan.Source.ID+" "+strings.Join(datasets, ","), then)
	e := PgiOpenOn(t, dsn)
	return &RdfSetup{E: e, Kg: kg, Plan: plan, Ref: RdfRefOf(t, e, kg, plan.Source.ID)}
}

// rdfRefOf reads what putting the source to the KG made, as AttachSource returned it, and changes nothing: AttachSource again
// would take numbers of the sequences.
func RdfRefOf(t TB, e *PgiEnv, kg graph.KG, source string) pgingest.SourceRef {
	t.Helper()
	ref := pgingest.SourceRef{Datasets: map[string]int64{}}
	q := "SELECT c." + pgingest.CatalogKGNo + ", s." + pgschema.ColSrcNo + " FROM " + pgingest.CatalogTable + " c JOIN " + pgschema.TableSourceState + " s ON s." + pgschema.ColKGID +
		" = c." + pgingest.CatalogKGID + " WHERE c." + pgingest.CatalogKGID + " = $1 AND s." + pgschema.ColSourceID + " = $2"
	if err := e.Admin.QueryRowContext(e.Ctx, q, kg.ID.String(), source).Scan(&ref.KGNo, &ref.SrcNo); err != nil {
		t.Fatalf("the source of the template: %v", err)
	}
	tx, err := e.Admin.BeginTx(e.Ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := pgingest.AttachRead(e.Ctx, tx, &ref); err != nil {
		t.Fatal(err)
	}
	return ref
}

func RdfHash(text string) []byte {
	h := kernel.HashBytes([]byte(text))
	return h[:]
}

// rdfRaw is a raw record the source keeps.
type RdfRaw struct {
	Dataset string
	Key     string
	Content string
	Fate    int16
}

// rdfStaged is a row the receiving staged. kind is what the receiving found of it against the raw record: the same rows have no
// fields, as the receiving writes them.
type RdfStaged struct {
	Dataset  string
	Page     int
	Row      int
	Key      string
	Content  string
	Kind     int16
	Filtered bool
}

// rdfWaitRow is a wait the source keeps.
type RdfWaitRow struct {
	Dataset string
	Key     string
	Kind    int16
	Runs    int
	First   time.Time
	Expired bool
}

func (s *RdfSetup) RdfNo(dataset string) int64 { return s.Ref.Datasets[dataset] }

func (s *RdfSetup) RdfPutRaw(t TB, rows ...RdfRaw) {
	t.Helper()
	for _, r := range rows {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate) VALUES ($1, $2, $3, $4, $5, 1, 100, $6)`,
			PgiTable(s.Ref, pgschema.TableRawRecord)), s.Ref.SrcNo, s.RdfNo(r.Dataset), r.Key, RdfHash(r.Content), pgingest.TextArray([]string{r.Content}), r.Fate)
	}
}

func (s *RdfSetup) RdfPutStage(t TB, rows ...RdfStaged) {
	t.Helper()
	for _, r := range rows {
		var hash, fields any
		if r.Kind != pgschema.ReceiveSame {
			hash, fields = RdfHash(r.Content), pgingest.TextArray([]string{r.Content})
		}
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, page, row_no, key, place, filtered, change_kind, raw_hash, fields) VALUES ($1, $2, $3, $4, $5, '', $6, $7, $8, $9)`,
			PgiTable(s.Ref, pgschema.TableStageRecord)), s.Ref.SrcNo, s.RdfNo(r.Dataset), r.Page, r.Row, r.Key, r.Filtered, r.Kind, hash, fields)
	}
}

func (s *RdfSetup) RdfPutWaits(t TB, rows ...RdfWaitRow) {
	t.Helper()
	for _, r := range rows {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_wait (src_no, dataset_no, key, kind, runs, first_at, expired) VALUES ($1, $2, $3, $4, $5, $6, $7)`, s.Ref.KGNo),
			s.Ref.SrcNo, s.RdfNo(r.Dataset), r.Key, r.Kind, r.Runs, r.First, r.Expired)
	}
}

// computing opens a run of the source, says what the receiving made of each dataset and moves the run to computing.
func (s *RdfSetup) RdfComputing(t TB, owner string, cover map[string]ingest.Coverage) ingest.RunLease {
	t.Helper()
	l := s.E.Open(t, s.Kg, s.Plan.Source.ID, owner)
	names := make([]string, 0, len(cover))
	for name := range cover {
		names = append(names, name)
	}
	sort.Strings(names)
	var lines []string
	for _, name := range names {
		lines = append(lines, fmt.Sprintf(`{"dataset":%q,"dataset_no":%d,"complete":%t,"coverage":%q}`, name, s.RdfNo(name), cover[name] == ingest.CoverageComplete, cover[name]))
	}
	s.E.Exec(t, `UPDATE sync_run SET counts = counts || $2::jsonb WHERE run_no = $1`, l.No, `{"receive":{"datasets":[`+strings.Join(lines, ",")+`]}}`)
	if err := s.E.St.AdvanceRun(s.E.Ctx, l, ingest.RunReceiving, ingest.RunComputing); err != nil {
		t.Fatal(err)
	}
	return l
}

// rdfStart is the start of the comparison at a time, with every dataset of the plan retiring unless it is named in keep.
func (s *RdfSetup) RdfStart(at time.Time, bucketRows int, keep ...string) ingest.RawDiffStart {
	st := ingest.RawDiffStart{Now: at, BucketRows: bucketRows}
	for _, d := range s.Plan.Source.Datasets {
		st.Datasets = append(st.Datasets, ingest.RawDiffDataset{Dataset: d.ID, Retire: !strings.Contains(strings.Join(keep, ","), d.ID)})
	}
	return st
}

// rdfRecord is a row of calc_record as the test reads it.
type RdfRecord struct {
	Dataset string
	Key     string
	Why     int16
	Fields  string
	Fate    int16
	Opened  int64
	Page    string
	Row     string
}

func (s *RdfSetup) RdfRecords(t TB) []RdfRecord {
	t.Helper()
	rows, err := s.E.Admin.QueryContext(s.E.Ctx, fmt.Sprintf(`SELECT d.dataset_id, c.key, c.why, c.fields::text, c.fate, c.opened_seq, coalesce(c.page::text, '-'), coalesce(c.row_no::text, '-')
		FROM "s_%d".calc_record c JOIN source_dataset d ON d.dataset_no = c.dataset_no ORDER BY d.dataset_id, c.key`, s.Ref.KGNo))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []RdfRecord
	for rows.Next() {
		var r RdfRecord
		if err := rows.Scan(&r.Dataset, &r.Key, &r.Why, &r.Fields, &r.Fate, &r.Opened, &r.Page, &r.Row); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// rdfWaitOut is a row of calc_wait as the test reads it.
type RdfWaitOut struct {
	Dataset string
	Key     string
	Kind    int16
	Runs    int
	First   time.Time
	Expired bool
}

func (s *RdfSetup) RdfCalcWaits(t TB) []RdfWaitOut {
	t.Helper()
	rows, err := s.E.Admin.QueryContext(s.E.Ctx, fmt.Sprintf(`SELECT d.dataset_id, c.key, c.kind, c.runs, c.first_at, c.expired
		FROM "s_%d".calc_wait c JOIN source_dataset d ON d.dataset_no = c.dataset_no ORDER BY d.dataset_id, c.key, c.kind`, s.Ref.KGNo))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []RdfWaitOut
	for rows.Next() {
		var w RdfWaitOut
		if err := rows.Scan(&w.Dataset, &w.Key, &w.Kind, &w.Runs, &w.First, &w.Expired); err != nil {
			t.Fatal(err)
		}
		w.First = w.First.UTC()
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// rdfRecordsOf is the records by key of a dataset.
func RdfByKey(rs []RdfRecord, dataset string) map[string]RdfRecord {
	out := map[string]RdfRecord{}
	for _, r := range rs {
		if r.Dataset == dataset {
			out[r.Key] = r
		}
	}
	return out
}

// rdfRun runs the whole comparison and fails the test on an error.
func (s *RdfSetup) RdfRun(t TB, l ingest.RunLease, st ingest.RawDiffStart) ingest.RawDiffReport {
	t.Helper()
	rep, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, st)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

// settle does to the raw records, the waits and the problems what the cleaning will do with what the comparison made (ADR-0102
// decision 4): a record the run opened is written over its raw record, a record that was closed is deleted, the waits of the source
// are written over by those of the run except the absences that closed a record, and the problem of a repeated key is the
// comparison's alone: it is put to record_problem from calc_problem, and the line of a key that the comparison made a record of
// (with a reason of its own, not those of the identification) and that no longer repeats is taken away, while a record that a later
// step made leaves the problem as it is. Then the run ends and the staged rows are emptied.
func (s *RdfSetup) RdfSettle(t TB, l ingest.RunLease) {
	t.Helper()
	k := s.Ref.KGNo
	raw := PgiTable(s.Ref, pgschema.TableRawRecord)
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM %s r USING "s_%d".calc_record c WHERE c.why = %d AND c.dataset_no = r.dataset_no AND c.key = r.key`, raw, k, pgschema.CalcWhyClosed))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate)
		SELECT src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate FROM "s_%d".calc_record WHERE why IN (%d, %d)
		ON CONFLICT (src_no, dataset_no, key) DO UPDATE SET raw_hash = excluded.raw_hash, fields = excluded.fields, decl_rev = excluded.decl_rev,
		opened_seq = excluded.opened_seq, fate = excluded.fate`, raw, k, pgschema.CalcWhyNew, pgschema.CalcWhyChanged))
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_problem p USING "s_%d".calc_record c WHERE c.why NOT IN (%d, %d) AND p.kind = 'duplicate_key' AND p.src_no = c.src_no AND p.dataset_no = c.dataset_no AND p.key = c.key`,
		k, k, pgschema.CalcWhyUnresolved, pgschema.CalcWhyExpanded))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_problem (src_no, dataset_no, key, def_no, field, kind, reason)
		SELECT c.src_no, c.dataset_no, c.key, p.def_no, p.field, p.kind, p.reason FROM "s_%d".calc_problem p JOIN "s_%d".calc_record c ON c.rid = p.rid WHERE p.kind = 'duplicate_key'`, k, k, k))
	s.E.Exec(t, fmt.Sprintf(`DELETE FROM "s_%d".record_wait WHERE src_no = $1`, k), s.Ref.SrcNo)
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".record_wait (src_no, dataset_no, key, kind, runs, first_at, expired)
		SELECT src_no, dataset_no, key, kind, runs, first_at, expired FROM "s_%d".calc_wait WHERE NOT (kind = %d AND expired)`, k, k, pgschema.WaitUnseen))
	if err := s.E.St.EndRun(s.E.Ctx, l, ingest.RunEnd{Stage: ingest.RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	trunc, err := pgschema.TruncateReceiveSQL(k, s.Ref.SrcNo)
	if err != nil {
		t.Fatal(err)
	}
	s.E.Exec(t, trunc)
}
