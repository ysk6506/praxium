package pgstore

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// ExtendStorageSchema is the physical addition of the following of a definition set (ADR-0142 decision 10 (a), ADR-0145): it brings
// the physical shape of a KG (its storage schema, its query schemas and the manifest of its record) up to a model that may be
// another one than the KG was made from, when pgschema.Diff from the manifest to the plan of the model is an addition. It is
// AdjustStorageSchema with the KG checked first and the cache of the server dropped after:
//
//   - A KG that is being made or deleted (ADR-0125, ADR-0126) is refused as not found, and one that is being restored as
//     CodeKGRestoring: the caller tries again later. So are the states that AdjustStorageSchema refuses (statistics still to be made,
//     another run building the indexes).
//   - It takes no lease and does not wait for a run or a read: the steps in a transaction take the lock of the KG's schema work and
//     the locks of the tables they add to, the indexes are built outside a transaction, and the query schemas are made one name to a
//     transaction (ADR-0126).
//   - A model that changes nothing in the shape (its hash is the one of the record: a set whose mappings alone changed) writes nothing
//     and makes no query schema again. A model that is not an addition (pgschema.CodeNotAdditive) changes nothing either.
//   - Done again, or after a stop in any step, it ends in the same shape: the record says what was added, and the query schemas
//     whose mark is the one of the plan are left as they are.
//
// The record is the shape and only grows (ADR-0142 decision 8). Which definitions the KG writes with is the record of
// kg_definition_event, which AdoptDefinitions moves under the lease; this call does not touch it.
func (s *Store) ExtendStorageSchema(ctx context.Context, kg graph.KGID, m SchemaModel) (SchemaRecord, error) {
	return s.extendStorageSchema(ctx, kg, m, buildPlan)
}

func (s *Store) extendStorageSchema(ctx context.Context, kg graph.KGID, m SchemaModel, plan planner) (SchemaRecord, error) {
	if kg.IsZero() {
		return SchemaRecord{}, kernel.Errorf(kernel.CodeInvalidValue, "the storage schema needs the id of a KG")
	}
	return s.adjustWith(ctx, kg, m, plan, extendable)
}

// extendable refuses the physical addition to a KG that is closed: one that is being made or deleted, and one whose head is in the
// middle of a restore. It runs in the first transaction, under the lock of the KG's schema work, after the record was read. A
// storage schema without a row of the list (CreateStorageSchema) has no head row and is not closed by a restore.
func extendable(ctx context.Context, tx *sql.Tx, rec SchemaRecord) error {
	var closed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+closedKGs+` d WHERE d.kg_id = $1)`, rec.KG.String()).Scan(&closed); err != nil {
		return dbErr(err, "look for the mark of a KG being made or deleted")
	}
	if closed {
		return errKGClosed(rec.KG)
	}
	var work string
	var floor int64
	err := tx.QueryRowContext(ctx, `SELECT work, work_floor FROM `+pgschema.Qualified(rec.Schema(), pgschema.TableHead)+` WHERE id = 1`).Scan(&work, &floor)
	switch {
	case isNoRows(err):
		return nil
	case err != nil:
		return dbErr(err, "read the head of the KG")
	case work == workRestoring:
		return kernel.Errorf(CodeKGRestoring, "KG %s is being restored to change number %d; its schema is extended once the restore ends", rec.KG, floor)
	}
	return nil
}
