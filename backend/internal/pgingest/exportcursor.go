package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The cursor of the copy of a KG into a graph of another store (migration 0016 of adapter.pgconn, ADR-0172). It is kept here, beside the
// record of runs, in the database the KG is in.

var _ graph.ExportKeeper = (*Store)(nil)

const exportColumns = "loaded, generation, applied_seq, ok, code, full_load, nodes, relationships, removed, graph_name, at, cause"

// ExportState is the state kept for a KG and a target (graph.ExportKeeper).
func (s *Store) ExportState(ctx context.Context, kg graph.KGID, target string) (graph.ExportState, bool, error) {
	var out graph.ExportState
	found := false
	err := s.read(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, "SELECT "+exportColumns+" FROM kg_export_cursor WHERE kg_id = $1 AND target = $2", kg.String(), target)
		err := row.Scan(&out.Loaded, &out.Generation, &out.Seq, &out.OK, &out.Code, &out.Full, &out.Nodes, &out.Relations, &out.Removed, &out.Graph, &out.At, &out.Cause)
		if isNoRows(err) {
			return nil
		}
		found = err == nil
		return err
	})
	return out, found, dbErr(err, "read the state of the copy of the KG")
}

// KeepExport keeps the state (graph.ExportKeeper). A KG that is deleted in the meantime keeps nothing: its rows go with it.
func (s *Store) KeepExport(ctx context.Context, kg graph.KGID, target string, st graph.ExportState) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := kgNoOf(ctx, tx, kg); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO kg_export_cursor (kg_id, target, `+exportColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
			ON CONFLICT (kg_id, target) DO UPDATE SET loaded = EXCLUDED.loaded, generation = EXCLUDED.generation, applied_seq = EXCLUDED.applied_seq,
			ok = EXCLUDED.ok, code = EXCLUDED.code, full_load = EXCLUDED.full_load, nodes = EXCLUDED.nodes, relationships = EXCLUDED.relationships,
			removed = EXCLUDED.removed, graph_name = EXCLUDED.graph_name, at = EXCLUDED.at, cause = EXCLUDED.cause`,
			kg.String(), target, st.Loaded, st.Generation, st.Seq, st.OK, st.Code, st.Full, st.Nodes, st.Relations, st.Removed, st.Graph, st.At.UTC(), ingest.CleanCause(st.Cause))
		return err
	})
	return dbErr(err, "keep the state of the copy of the KG")
}
