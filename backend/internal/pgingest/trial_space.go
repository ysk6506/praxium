package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The space of a trial (ADR-0245): a schema of its own, trial_<no>, in which a trial ingest runs the real flow of a run of a source.
//
//   - The work tables (the staged rows of the source, the tables of the computation and the difference) are made in it as a KG is made with them.
//   - The record of runs (the source, its datasets, the runs, the KG in the list) is a copy of the rows the trial needs in tables of the same names, which the
//     path of the transaction puts before the shared ones. No other server can take the run of a trial over: it is in no table they read.
//   - The other tables of the KG are views of the real ones that refuse a write (trial_ingest_refuse_write), so that a trial reads what the KG knows and cannot
//     change it.

// ledgerTables are the tables of the record of runs a trial copies (their structure; the rows are the ones the trial needs).
var ledgerTables = []string{
	pgschema.TableSourceState, pgschema.TableSourceDataset, pgschema.TableSyncRun, pgschema.TableSyncRunRequest, "sync_run_input",
	pgschema.TableSyncRunDefinitions, catalogTable, "kg_deleting", "kg_making",
	tableIdentityUpgrade, // empty: a trial computes no KG whole for an upgrade
}

// ForTrial is the store a trial drives the flow of a run with: the same store, with the work tables, the KG's other tables and the record of runs of the
// trial's own schema (BuildTrialSpace makes it).
func (s *Store) ForTrial(no int64) *Store {
	c := *s
	c.work, c.mirror, c.ledger = TrialSchema(no), TrialSchema(no), TrialSchema(no)
	return &c
}

// BuildTrialSpace makes what a trial runs in (see above) for the source of the KG, with the datasets of the candidate. A source that is put to the KG keeps its
// numbers (the trial reads its raw records as they are); a source that is not is put to the trial alone, with numbers of its own and no record.
func (s *Store) BuildTrialSpace(ctx context.Context, no int64, kg graph.KGID, source string, datasets []string, types []int) (SourceRef, error) {
	var ref SourceRef
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		kgNo, err := kgNoOf(ctx, tx, kg)
		if err != nil {
			return err
		}
		sp := pgschema.Space{KGNo: kgNo, Work: TrialSchema(no), Mirror: TrialSchema(no), Ledger: TrialSchema(no)}
		if err := makeWorkTables(ctx, tx, sp); err != nil {
			return err
		}
		shared, err := copyLedger(ctx, tx, sp, kg)
		if err != nil {
			return err
		}
		if err := mirrorKG(ctx, tx, sp, types); err != nil {
			return err
		}
		ref, err = putTrialSource(ctx, tx, sp, trialSource{shared: shared, kg: kg, id: source, datasets: datasets})
		return err
	})
	return ref, err
}

func makeWorkTables(ctx context.Context, tx *sql.Tx, sp pgschema.Space) error {
	for _, st := range sp.WorkTableSteps() {
		if _, err := tx.ExecContext(ctx, st.SQL); err != nil {
			return dbErr(err, "make the "+st.What+" "+st.Name+" of the trial")
		}
	}
	return nil
}

// copyLedger makes the tables of the record of runs of the trial and puts the KG in the list of its own.
func copyLedger(ctx context.Context, tx *sql.Tx, sp pgschema.Space, kg graph.KGID) (string, error) {
	var shared string
	if err := tx.QueryRowContext(ctx, "SELECT current_schema()").Scan(&shared); err != nil {
		return "", dbErr(err, "read the schema of the shared tables")
	}
	schema := pgschema.QuoteIdent(sp.Ledger)
	for _, t := range ledgerTables {
		q := "CREATE TABLE " + schema + "." + pgschema.QuoteIdent(t) + " (LIKE " + pgschema.Qualified(shared, t) + " INCLUDING DEFAULTS INCLUDING CONSTRAINTS INCLUDING INDEXES)"
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return "", dbErr(err, "make the copy of "+t+" of the trial")
		}
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO "+schema+"."+catalogTable+" SELECT * FROM "+pgschema.Qualified(shared, catalogTable)+" WHERE "+catalogKGID+" = $1", kg.String())
	return shared, dbErr(err, "copy the KG into the record of the trial")
}

// mirrorKG makes a view for each table of the KG that is not a work table, and the trigger that refuses a write to it; the tables of the types the candidate
// has that the KG does not are made empty beside them.
func mirrorKG(ctx context.Context, tx *sql.Tx, sp pgschema.Space, types []int) error {
	names, err := kgTables(ctx, tx, sp)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, name := range names {
		have[name] = true
	}
	var missing []int
	for _, no := range types {
		if !have[pgschema.TypeTable(no)] {
			missing = append(missing, no)
		}
	}
	for _, st := range sp.TypeTableSteps(missing) {
		if _, err := tx.ExecContext(ctx, st.SQL); err != nil {
			return dbErr(err, "make the table "+st.Name+" of a type the KG does not have")
		}
	}
	for _, name := range names {
		view := pgschema.Qualified(sp.Mirror, name)
		stmts := []string{
			"CREATE VIEW " + view + " AS SELECT * FROM " + pgschema.Qualified(sp.KGSchema(), name),
			"CREATE TRIGGER trial_read_only INSTEAD OF INSERT OR UPDATE OR DELETE ON " + view + " FOR EACH ROW EXECUTE FUNCTION trial_ingest_refuse_write()",
		}
		if _, err := tx.ExecContext(ctx, strings.Join(stmts, "; ")); err != nil {
			return dbErr(err, "make the view of "+name+" of the KG")
		}
	}
	return nil
}

// kgTables are the names of the tables of the KG a trial reads by a view: the ones that are not work tables.
func kgTables(ctx context.Context, tx *sql.Tx, sp pgschema.Space) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') ORDER BY c.relname`, sp.KGSchema())
	if err != nil {
		return nil, dbErr(err, "list the tables of the KG")
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, dbErr(err, "list the tables of the KG")
		}
		if !pgschema.IsWorkTable(name) {
			names = append(names, name)
		}
	}
	return names, dbErr(rows.Err(), "list the tables of the KG")
}

// trialSource is the source a trial is of: its id and the ids of its datasets in the candidate, the KG, and the schema of the shared record of runs.
type trialSource struct {
	shared   string
	kg       graph.KGID
	id       string
	datasets []string
}

// putTrialSource gives the record of the trial the sources of the KG with the numbers they have (and the mark that the run of the trial receives the whole of its
// source), and a source of the trial alone when the KG does not have the source. The datasets of the candidate that the source does not have are added.
func putTrialSource(ctx context.Context, tx *sql.Tx, sp pgschema.Space, in trialSource) (SourceRef, error) {
	shared, kg, source, datasets := in.shared, in.kg, in.id, in.datasets
	ref := SourceRef{KGNo: sp.KGNo, Datasets: map[string]int64{}}
	schema := pgschema.QuoteIdent(sp.Ledger)
	// every source of the KG is in the record of the trial, with the numbers it has: the plans of the KG are read by them, and the trial reads the raw records of a
	// source as they are
	if _, err := tx.ExecContext(ctx, "INSERT INTO "+schema+"."+pgschema.TableSourceState+" SELECT * FROM "+pgschema.Qualified(shared, pgschema.TableSourceState)+" WHERE "+
		pgschema.ColKGID+" = $1", kg.String()); err != nil {
		return ref, dbErr(err, "copy the sources into the record of the trial")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO "+schema+"."+pgschema.TableSourceDataset+" SELECT d.* FROM "+pgschema.Qualified(shared, pgschema.TableSourceDataset)+" d JOIN "+schema+"."+
		pgschema.TableSourceState+" s ON s."+pgschema.ColSrcNo+" = d."+pgschema.ColSrcNo); err != nil {
		return ref, dbErr(err, "copy the datasets into the record of the trial")
	}
	var has bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+schema+"."+pgschema.TableSourceState+" WHERE "+pgschema.ColSourceID+" = $1)", source).Scan(&has); err != nil {
		return ref, dbErr(err, "look for the source in the record of the trial")
	}
	if !has {
		// as a source put to the KG (AttachSource): the trial of a source the KG does not have computes only what the source's records reach
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+schema+"."+pgschema.TableSourceState+" ("+pgschema.ColKGID+", "+pgschema.ColSourceID+", full_compute) SELECT $1::text, $2::text, "+
			pgschema.NewSourceFullComputeSQL(schema+"."+pgschema.TableSourceState, "$1::text"), kg.String(), source); err != nil {
			return ref, dbErr(err, "put the source to the record of the trial")
		}
	}
	// a trial receives the whole source, whatever the last read of it was
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("UPDATE %s.%s SET full_receive = true WHERE %s = $1", schema, pgschema.TableSourceState, pgschema.ColSourceID), source); err != nil {
		return ref, dbErr(err, "mark that the trial receives the whole source")
	}
	if err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColSrcNo+" FROM "+schema+"."+pgschema.TableSourceState+" WHERE "+pgschema.ColSourceID+" = $1", source).Scan(&ref.SrcNo); err != nil {
		return ref, dbErr(err, "read the number of the source of the trial")
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO "+schema+"."+pgschema.TableSourceDataset+" ("+pgschema.ColSrcNo+", "+pgschema.ColDatasetID+", "+pgschema.ColDeclHash+
		") SELECT $1, d, ''::bytea FROM unnest($2::text[]) AS d ON CONFLICT ("+pgschema.ColSrcNo+", "+pgschema.ColDatasetID+") DO NOTHING", ref.SrcNo, textArray(datasets)); err != nil {
		return ref, dbErr(err, "add the datasets of the candidate to the record of the trial")
	}
	// the path of this transaction is the shared one: put the schema of the trial before it for the read of the datasets
	if _, err := tx.ExecContext(ctx, "SELECT set_config('search_path', quote_ident($1) || ', ' || current_setting('search_path'), true)", sp.Ledger); err != nil {
		return ref, dbErr(err, "put the schema of the trial on the path")
	}
	if err := attachRead(ctx, tx, &ref); err != nil {
		return ref, err
	}
	return ref, trialPartitions(ctx, tx, sp, ref)
}

// trialPartitions makes the partitions of the source in the staged tables of the trial, and, for a source the KG does not have, a table of raw records of its own
// (empty: the trial reads no record of the source's that was kept).
func trialPartitions(ctx context.Context, tx *sql.Tx, sp pgschema.Space, ref SourceRef) error {
	steps, err := sp.ReceivePartitionSteps(ref.SrcNo)
	if err != nil {
		return err
	}
	for _, st := range steps {
		if _, err := tx.ExecContext(ctx, st.SQL); err != nil {
			return dbErr(err, "run the step that makes the "+st.What+" "+st.Name+" of the trial")
		}
	}
	raw := pgschema.SourcePartition(pgschema.TableRawRecord, ref.SrcNo)
	var has bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2)`,
		sp.Mirror, raw).Scan(&has); err != nil {
		return dbErr(err, "look for the raw records of the source")
	}
	if has {
		return nil
	}
	_, err = tx.ExecContext(ctx, "CREATE TABLE "+pgschema.Qualified(sp.Work, raw)+" (LIKE "+pgschema.Qualified(sp.KGSchema(), pgschema.TableRawRecord)+" INCLUDING DEFAULTS)")
	return dbErr(err, "make the raw records of the source of the trial")
}
