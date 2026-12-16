package pgingest

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The generation of the key a KG hashes its confidential values with (migration 0031 of adapter.pgconn, ADR-0244). It is kept here, beside the
// record of runs, in the database the KG is in: it is not a secret (the key is a file outside the database), only which key the rows of the KG were
// hashed with. A KG without a row has the first generation.

var _ graph.HashKeyKeeper = (*Store)(nil)

// HashKeyOf is the generation of the KG and from which change number its rows have it (graph.HashKeyKeeper).
func (s *Store) HashKeyOf(ctx context.Context, kg graph.KGID) (graph.HashKeyState, error) {
	st := graph.HashKeyState{Gen: graph.HashKeyLegacy}
	err := s.read(ctx, func(tx *sql.Tx) error {
		var found bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+catalogTable+" WHERE "+catalogKGID+" = $1)", kg.String()).Scan(&found); err != nil {
			return err
		}
		if !found {
			return kernel.Errorf(graph.CodeKGNotFound, "no KG %q", kg)
		}
		return readHashKey(ctx, tx, kg, &st)
	})
	return st, dbErr(err, "read the generation of the hash key of the KG")
}

func readHashKey(ctx context.Context, tx *sql.Tx, kg graph.KGID, st *graph.HashKeyState) error {
	err := tx.QueryRowContext(ctx, `SELECT gen, from_seq FROM kg_hash_key WHERE kg_id = $1`, kg.String()).Scan(&st.Gen, &st.FromSeq)
	if isNoRows(err) {
		*st = graph.HashKeyState{Gen: graph.HashKeyLegacy}
		return nil
	}
	return err
}

// StartHashKey gives a KG that has no change applied and no generation the second generation (graph.HashKeyKeeper). The head of the KG is read
// under a lock, so that a run that applies its first change at the same time is before or after, never in between.
func (s *Store) StartHashKey(ctx context.Context, kg graph.KGID) (graph.HashKeyState, error) {
	st := graph.HashKeyState{Gen: graph.HashKeyLegacy}
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		kgNo, err := kgNoOf(ctx, tx, kg)
		if err != nil {
			return err
		}
		if err := readHashKey(ctx, tx, kg, &st); err != nil || st.Gen != graph.HashKeyLegacy || hasRow(ctx, tx, kg) {
			return err
		}
		var applied int64
		if err := tx.QueryRowContext(ctx, "SELECT applied_seq FROM "+pgschema.TableRef(kgNo, pgschema.TableHead)+" WHERE id = 1 FOR UPDATE").Scan(&applied); err != nil {
			return err
		}
		if applied != 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO kg_hash_key (kg_id, gen, from_seq, moved_at) VALUES ($1, $2, 0, now()) ON CONFLICT (kg_id) DO NOTHING`,
			kg.String(), graph.HashKeyInstall); err != nil {
			return err
		}
		return readHashKey(ctx, tx, kg, &st)
	})
	return st, dbErr(err, "start the hash key of the KG")
}

func hasRow(ctx context.Context, tx *sql.Tx, kg graph.KGID) bool {
	var has bool
	return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM kg_hash_key WHERE kg_id = $1)`, kg.String()).Scan(&has) == nil && has
}

// MoveHashKey gives a KG the second generation from the change number given, and does nothing for a KG that has it (graph.HashKeyKeeper).
func (s *Store) MoveHashKey(ctx context.Context, kg graph.KGID, fromSeq int64) error {
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		if _, err := kgNoOf(ctx, tx, kg); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO kg_hash_key (kg_id, gen, from_seq, moved_at) VALUES ($1, $2, $3, now())
			ON CONFLICT (kg_id) DO UPDATE SET gen = EXCLUDED.gen, from_seq = EXCLUDED.from_seq, moved_at = EXCLUDED.moved_at WHERE kg_hash_key.gen < EXCLUDED.gen`,
			kg.String(), graph.HashKeyInstall, fromSeq)
		return err
	})
	return dbErr(err, "move the hash key of the KG")
}

// InstallToken is the token of the installation (migration 0008): the name of the file of the hash key of the installation is made of it, so
// that a database that is restored on another server finds its key again, and two installations on one computer have two keys.
func (s *Store) InstallToken(ctx context.Context) (string, error) {
	var token string
	err := s.read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT token FROM install_token WHERE id = 1`).Scan(&token)
	})
	if err != nil {
		return "", dbErr(err, "read the token of the installation")
	}
	return token, pgschema.CheckInstallToken(token)
}
