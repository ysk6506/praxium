package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The marks of the sources and what the safeguards count (ADR-0130). source_state keeps for each source whether its next run receives it
// whole (full_receive), whether the next run of its KG computes everything (full_compute: a source of the KG that is marked marks the KG) and
// the definition set it applied last (applied_definition_set, none before its first apply) with the number of the rules of the computation
// it applied by (applied_computation_rules, ADR-0150). A run reads them once, when its receiving
// begins, and keeps what it read under "marks" in its counts with the generation of its KG, so that every step and every server that takes
// the run over sees the same; the cleaning (⑤) puts out the marks the run did the work of, unless the KG was restored meanwhile.

var _ ingest.LiveCounter = (*Store)(nil)

// tableIdentityUpgrade holds a row for every source whose KG has still to be computed whole because it was upgraded from a release that computed the identity of
// objects another way (ADR-0266 decision 6; migration 0042 writes the rows).
const tableIdentityUpgrade = "identity_upgrade"

// setChangedSQL says that the source applied by other definitions than the run's. A run opened with the set of its source (ADR-0235) is
// told by it from the set of the source the source applied last, when a run of it that applied is kept; a run opened without one, or a
// source whose last applied set is not kept, is told by the set of the bundle (applied_definition_set), which is another one whenever any
// source of the KG changed.
var setChangedSQL = "CASE WHEN " + pgschema.RunSourceSetSQL("r") + " IS NOT NULL AND " + pgschema.AppliedSourceSetSQL("s."+pgschema.ColSrcNo) + " IS NOT NULL THEN " +
	pgschema.AppliedSourceSetSQL("s."+pgschema.ColSrcNo) + " IS DISTINCT FROM " + pgschema.RunSourceSetSQL("r") +
	" ELSE s.applied_definition_set IS DISTINCT FROM r." + pgschema.ColDefSetHash + " END"

// runMarks is what a run read of the marks, as its counts keep it.
type runMarks struct {
	FullReceive bool `json:"full_receive"`
	FullCompute bool `json:"full_compute"`
	// Marked is the sources of the KG whose full_compute was set.
	Marked     []int64 `json:"marked"`
	First      bool    `json:"first"`
	SetChanged bool    `json:"set_changed"`
	Generation int64   `json:"generation"`
	// Rules is the number of the rules of the computation of the program that read the marks (ingest.ComputationRules), and RulesChanged
	// says that the source applied last by another number (ADR-0150). The cleaning writes Rules as the number the source applied by: a run
	// that began before the marks kept a number writes 0, so that the next run computes everything.
	Rules        int  `json:"rules"`
	RulesChanged bool `json:"rules_changed"`
	// Decision is a run that computes again what a decision about duplicates touched (ADR-0265): it reads no source, so it asks for nothing to be computed or received
	// whole, and its cleaning leaves the marks and the definition set of the source as they are.
	Decision bool `json:"decision,omitempty"`
	// Upgrade is the first computation of a KG that was upgraded (identity_upgrade): it computes everything once, also when it is the turn of a decision, and the
	// merges the records make in it are told with the cause upgrade.
	Upgrade bool `json:"upgrade,omitempty"`
}

func (m runMarks) marks() ingest.SourceMarks {
	if m.Decision {
		return ingest.SourceMarks{FullCompute: m.Upgrade}
	}
	return ingest.SourceMarks{FullReceive: m.FullReceive, FullCompute: m.FullCompute || m.Upgrade, First: m.First, SetChanged: m.SetChanged, RulesChanged: m.RulesChanged}
}

// fixMarks writes the marks to the counts of the run when they are not there, and gives what the counts have. The source's own row says
// whether it is received whole and what it applied; any source of the KG marks the KG to be computed whole; the head of the KG gives its
// generation. One statement reads them, so a restore that marks the sources and raises the generation in one transaction is seen whole or
// not at all. The attempt is the condition.
func fixMarks(ctx context.Context, tx *sql.Tx, sp pgschema.Space, l ingest.RunLease) (runMarks, error) {
	state, sync := pgschema.TableSourceState, pgschema.TableSyncRun
	marked := "o.kg_id = r.kg_id AND o.full_compute"
	_, err := tx.ExecContext(ctx, "UPDATE "+sync+" r SET counts = r.counts || jsonb_build_object('marks', jsonb_build_object("+
		"'full_receive', s.full_receive, 'full_compute', EXISTS (SELECT 1 FROM "+state+" o WHERE "+marked+"), "+
		"'marked', COALESCE((SELECT jsonb_agg(o.src_no ORDER BY o.src_no) FROM "+state+" o WHERE "+marked+"), '[]'::jsonb), "+
		"'first', s.applied_definition_set IS NULL, "+
		"'set_changed', s.applied_definition_set IS NOT NULL AND "+setChangedSQL+", "+
		"'rules', $3::int, 'rules_changed', s.applied_definition_set IS NOT NULL AND s."+pgschema.ColAppliedRules+" <> $3::int, "+
		"'generation', (SELECT h.generation FROM "+sp.Ref(pgschema.TableHead)+" h WHERE h.id = 1)) || CASE WHEN r."+pgschema.ColTrigger+" = '"+ingest.TriggerDecision+"' THEN '{\"decision\": true}'::jsonb ELSE '{}'::jsonb END"+
		" || CASE WHEN (SELECT true FROM "+state+" o JOIN "+tableIdentityUpgrade+" u ON u.src_no = o.src_no WHERE o.kg_id = r.kg_id LIMIT 1) THEN '{\"upgrade\": true}'::jsonb ELSE '{}'::jsonb END) FROM "+state+
		" s WHERE s.src_no = r.src_no AND r.run_no = $1 AND r.attempt = $2 AND NOT r.counts ? 'marks'", l.No, l.Attempt, ingest.ComputationRules)
	if err != nil {
		return runMarks{}, dbErr(err, "keep the marks of the source")
	}
	var text []byte
	if err := tx.QueryRowContext(ctx, "SELECT counts -> 'marks' FROM "+sync+" WHERE run_no = $1 AND attempt = $2", l.No, l.Attempt).Scan(&text); err != nil {
		if isNoRows(err) {
			return runMarks{}, miss(ctx, tx, l)
		}
		return runMarks{}, dbErr(err, "read the marks of the source")
	}
	return marksOf(text)
}

// marksOf reads the marks a run keeps (none when the run has not received: a test that stages rows by hand).
func marksOf(text []byte) (runMarks, error) {
	var m runMarks
	if len(text) == 0 || string(text) == "null" {
		return m, nil
	}
	if err := json.Unmarshal(text, &m); err != nil {
		return m, kernel.Wrap(kernel.CodeInternal, err, "read the marks of the run")
	}
	return m, nil
}

// putOutMarks puts out the marks the run did the work of, in the cleaning (⑤): full_compute of the sources that marked the KG when the run
// read the marks (it computed everything), and full_receive of its source when every dataset of the source was read whole (complete: a
// dataset left out or read as what was seen keeps records that were not compared). Neither is put out when the generation of the KG is not the one the run read: a restore came between, and its marks
// stand for the next run.
func putOutMarks(ctx context.Context, tx *sql.Tx, r *stlRun) (int, error) {
	m := r.marks
	if !m.FullCompute && !m.FullReceive {
		return 0, nil
	}
	same := "(SELECT h.generation FROM " + r.t(pgschema.TableHead) + " h WHERE h.id = 1) = $3"
	var read []string
	for _, d := range r.cover {
		if d.Coverage == ingest.CoverageComplete {
			read = append(read, strconv.FormatInt(d.DatasetNo, 10))
		}
	}
	res, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceState+" s SET full_compute = s.full_compute AND NOT (s.src_no = ANY($2::text::int[])), "+
		"full_receive = s.full_receive AND NOT (s.src_no = $1 AND $4 AND NOT EXISTS (SELECT 1 FROM "+pgschema.TableSourceDataset+
		" d WHERE d.src_no = $1 AND NOT d.dataset_no = ANY($5::text::int[]))) WHERE s.kg_id = (SELECT k.kg_id FROM "+pgschema.TableSourceState+
		" k WHERE k.src_no = $1) AND "+same+" AND (s.src_no = $1 OR s.src_no = ANY($2::text::int[]))",
		r.srcNo, intArrayText(m.Marked), m.Generation, m.FullReceive, textArray(read))
	if err != nil {
		return 0, dbErr(err, "put out the marks the run did the work of")
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// intArrayText is the text of an array of numbers for a parameter that is cast ($n::text::int[]).
func intArrayText(nos []int64) string {
	items := make([]string, len(nos))
	for i, no := range nos {
		items[i] = strconv.FormatInt(no, 10)
	}
	return textArray(items)
}

// LiveObjects counts the objects of the types of a KG that are alive (the rows of the table of each type: a retired object leaves it), each
// type up to its bound: see ingest.LiveCounter. A statement reads at most the bound of rows of the table of its type and no other table.
func (s *Store) LiveObjects(ctx context.Context, kg graph.KGID, bounds map[int]int) (map[int]int, error) {
	types := make([]int, 0, len(bounds))
	for no, n := range bounds {
		if n < 0 {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "the objects of the type %d are counted up to %d", no, n)
		}
		types = append(types, no)
	}
	sort.Ints(types)
	out := make(map[int]int, len(types))
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		sp, err := s.spaceOfRun(ctx, tx, kg.String())
		if err != nil {
			return err
		}
		for _, no := range types {
			var n int
			query := liveObjectsSQL(sp, no)
			if s.liveSeen != nil {
				s.liveSeen(tx, "count the objects alive", query, []any{bounds[no]})
			}
			if err := tx.QueryRowContext(ctx, query, bounds[no]).Scan(&n); err != nil {
				return dbErr(err, "count the objects of a type that are alive")
			}
			out[no] = n
		}
		return nil
	})
	return out, err
}

// liveObjectsSQL counts the rows of the table of a type, up to $1.
func liveObjectsSQL(sp pgschema.Space, typeNo int) string {
	return "SELECT count(*) FROM (SELECT 1 FROM " + sp.Ref(pgschema.TypeTable(typeNo)) + " LIMIT $1) x"
}
