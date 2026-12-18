package pgstore

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The record of the definitions a KG writes with is the shared table kg_definition_event (migration 0012, ADR-0142
// decision 7, ADR-0144): the last row of a KG is what it writes with, and a KG without a row writes with the hash of its
// row of the list. The rows are moved under the KG's lease only, so AcquireLease, which compares them with the asker's
// hash, and AdoptDefinitions take the lease row in modes that exclude each other.

var _ graph.DefinitionCatalog = (*Store)(nil)

const definitionColumns = `ordinal, definition_set_no, definition_set_hash, model_hash, from_seq, generation, cause, at`

// lastDefinition reads the last row of the record of a KG; has is false when there is none.
func lastDefinition(ctx context.Context, tx *sql.Tx, kg graph.KGID) (ev graph.DefinitionEvent, has bool, err error) {
	ev, _, has, err = lastWriting(ctx, tx, kg)
	return ev, has, err
}

// currentDefinition is the hash a KG writes with: that of its last row, or made, what it was made with.
func currentDefinition(ctx context.Context, tx *sql.Tx, kg graph.KGID, made kernel.Hash) (kernel.Hash, error) {
	ev, has, err := lastDefinition(ctx, tx, kg)
	if err != nil || !has {
		return made, err
	}
	return ev.SetHash, nil
}

// scanDefinition reads a row of definitionColumns and then the columns of extra; "no rows" passes unchanged.
func scanDefinition(sc scanner, extra ...any) (graph.DefinitionEvent, error) {
	var (
		ev         graph.DefinitionEvent
		set, model []byte
		cause      string
	)
	if err := sc.Scan(append([]any{&ev.Ordinal, &ev.SetNo, &set, &model, &ev.FromSeq, &ev.Generation, &cause, &ev.At}, extra...)...); err != nil {
		if isNoRows(err) {
			return ev, err
		}
		return ev, dbErr(err, "read the definitions of a KG")
	}
	ev.Cause, ev.At = graph.DefinitionCause(cause), ev.At.UTC()
	var err error
	if ev.SetHash, err = hashOf(set); err != nil {
		return ev, err
	}
	ev.ModelHash, err = hashOf(model)
	return ev, err
}

// AdoptDefinitions implements graph.DefinitionCatalog. In one transaction of the applier: the head row is locked as by every
// write (a KG that is being restored, deleted or made is refused there), no abandon or chunked apply may be half done, the
// lease must be the request's and alive at its Now with an engine not older than the applied one, and then a row is
// written when the request changes what the KG writes with. A request that is sent again after its COMMIT got no answer
// finds its row and writes nothing, so it needs no resolve.
func (s *Store) AdoptDefinitions(ctx context.Context, req graph.AdoptRequest) (graph.KG, error) {
	if err := req.Check(); err != nil {
		return graph.KG{}, err
	}
	a, err := s.access(ctx, req.KG)
	if err != nil {
		return graph.KG{}, err
	}
	err = a.sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		cur, err := loadKGHead(ctx, tx, a, true)
		if err != nil {
			return err
		}
		if cur.work == workAbandoning || cur.head.Open() {
			return kernel.Errorf(graph.CodeApplyInProgress, "an apply of KG %s is half done: end it before the definitions move", req.KG)
		}
		lease, err := s.loadLease(ctx, tx, a, lockShare, req.Now)
		if err != nil {
			return err
		}
		if err := lease.holds(req.Lease); err != nil {
			return err
		}
		if req.Lease.Semantic < cur.head.AppliedSemanticVersion {
			return kernel.Errorf(graph.CodeSemanticTooLow, "engine %d is below the applied %d", req.Lease.Semantic, cur.head.AppliedSemanticVersion)
		}
		return s.writeAdopt(ctx, tx, req, a.cat.definition, cur)
	})
	s.forget(req.KG)
	if err != nil {
		return graph.KG{}, err
	}
	return s.kgOf(ctx, a)
}

// writeAdopt is the last part of a move, after the checks of the head and the lease: a row when the request changes what the KG
// writes with (made is what it was made with) and the shape has a place for the model (adoptFits), nothing otherwise.
func (s *Store) writeAdopt(ctx context.Context, tx *sql.Tx, req graph.AdoptRequest, made kernel.Hash, cur kgHeadRow) error {
	last, has, err := lastDefinition(ctx, tx, req.KG)
	if err != nil || !req.Changes(last, has, made) {
		return err
	}
	if err := s.adoptFits(ctx, tx, req); err != nil {
		return err
	}
	if err := noRunOfOtherSet(ctx, tx, req); err != nil {
		return err
	}
	ev := req.Event(last.Ordinal+1, cur.generation, cur.head.AppliedSeq)
	return insertDefinition(ctx, tx, req.KG, ev, s.standardOf(req.SetHash), "write the definitions of the KG")
}

// standardOf is the standard model of the rows this store writes: the one of the model the provider gives for the set (the server's), or
// this build's when it gives none (a provider that fails gives the zero model, whose standard model is this build's).
func (s *Store) standardOf(set kernel.Hash) kernel.Hash {
	m, _ := s.models(set)
	return m.standard()
}

// adoptFits refuses a move to definitions whose model the physical shape of the KG has no place for (ADR-0145 decision 7,
// ADR-0149): the physical addition comes first (ADR-0142 decision 10), so writes under the new definitions find a place for every
// value. The model is known when the provider gives, for the requested set, a model whose registry has the requested model hash; a
// move to a model this server does not hold is not judged here (the server that holds it judges its writes).
func (s *Store) adoptFits(ctx context.Context, tx *sql.Tx, req graph.AdoptRequest) error {
	m, err := s.models(req.SetHash)
	if err != nil || m.Registry == nil || m.Registry.Hash() != req.ModelHash {
		return nil
	}
	rec, ok, err := readRecord(ctx, tx, req.KG)
	if err != nil || !ok {
		return err
	}
	plan, err := modelManifest(rec, m)
	if err != nil {
		return err
	}
	if err := pgschema.Covers(rec.Manifest, plan); err != nil {
		return mismatch(ReasonFollowPending, "the storage schema of the KG %s has no place yet for the model of the definitions D-%d (%s); "+
			"add the model to the schema first (the physical addition), then move the KG", req.KG, req.SetNo, plainOf(err))
	}
	return nil
}

// noRunOfOtherSet refuses a move while a run of the KG that is not over reads by another definition set (ADR-0156 decision 4): it applies
// with its own set to its end, so the KG moves once it is over. The check and the write are one transaction under the lock of the
// definitions of the KG, which the opening of a run shares (adapter.pgingest), so a run opened by any process, a server that starts
// included, is seen, and none is opened between the check and the write (ADR-0162). A run that waits for a person, and a run of a set above the one the KG
// moves to, are not looked at (ADR-0260): the first takes the newest set when it is confirmed, the second brings the KG on itself.
func noRunOfOtherSet(ctx context.Context, tx *sql.Tx, req graph.AdoptRequest) error {
	if _, err := tx.ExecContext(ctx, pgschema.LockKGDefinitionsSQL(true), req.KG.String()); err != nil {
		return dbErr(err, "lock the definitions of the KG")
	}
	var run int64
	err := tx.QueryRowContext(ctx, pgschema.RunOfOtherSetSQL(), req.KG.String(), hashBytes(req.SetHash), req.SetNo).Scan(&run)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return dbErr(err, "look for a run of the KG of other definitions")
	}
	return mismatch(ReasonFollowPending, "the run %d of the KG %s reads by other definitions and is not over; the KG moves to D-%d once it is",
		run, req.KG, req.SetNo)
}

// DefinitionEvents implements graph.DefinitionCatalog. A KG that is being deleted or made is not found (ADR-0125, ADR-0126).
func (s *Store) DefinitionEvents(ctx context.Context, id graph.KGID) ([]graph.DefinitionEvent, error) {
	a, err := s.access(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []graph.DefinitionEvent
	err = a.sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
		var closed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM `+closedKGs+` d WHERE d.kg_id = $1)`, id.String()).Scan(&closed); err != nil {
			return dbErr(err, "look for the mark of a KG being made or deleted")
		}
		if closed {
			return errKGClosed(id)
		}
		rows, err := tx.QueryContext(ctx, `SELECT `+definitionColumns+` FROM kg_definition_event WHERE kg_id = $1 ORDER BY ordinal`, id.String())
		if err != nil {
			return dbErr(err, "list the definitions of a KG")
		}
		defer rows.Close()
		for rows.Next() {
			ev, err := scanDefinition(rows)
			if err != nil {
				return err
			}
			out = append(out, ev)
		}
		return dbErr(rows.Err(), "list the definitions of a KG")
	})
	return out, err
}
