package pgstore

import (
	"context"
	"database/sql"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Numbers are the version numbers the database of a running server says it has (GET /v1/server-info, ADR-0214): the last migration applied, the
// storage format, and the generator that made the query schema of each KG.
type Numbers struct {
	MigrationsApplied int
	StorageFormat     int
	KGs               []KGGenerator
}

// KGGenerator is the generator number of the storage schema of one KG and the state its record says.
type KGGenerator struct {
	KG        graph.KGID
	Name      string
	Generator int
	State     string
	// LegacyHashKey says that the KG has rows and is hashed with the fixed key of the first generation (ADR-0244): it stays so until an operator moves it.
	LegacyHashKey bool
}

// Numbers reads the numbers of the database. A KG that has no record of its storage schema is left out.
func (s *Store) Numbers(ctx context.Context) (Numbers, error) {
	var out Numbers
	sh := s.rt.all()[0]
	err := sh.tx(ctx, migrationRole, true, func(tx *sql.Tx) (err error) {
		if out.MigrationsApplied, err = pgconn.MigrationsApplied(ctx, tx); err == nil {
			out.StorageFormat, err = pgconn.StoredStorageFormat(ctx, tx)
		}
		return err
	})
	if err != nil {
		return Numbers{}, err
	}
	kgs, err := s.ListKGs(ctx)
	if err != nil {
		return Numbers{}, err
	}
	for _, kg := range kgs {
		rec, err := s.StorageSchema(ctx, kg.ID)
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			continue
		}
		if err != nil {
			return Numbers{}, err
		}
		legacy, err := s.legacyHashKey(ctx, sh, kg.ID)
		if err != nil {
			return Numbers{}, err
		}
		out.KGs = append(out.KGs, KGGenerator{KG: kg.ID, Name: kg.Name, Generator: rec.GeneratorVersion, State: rec.State, LegacyHashKey: legacy})
	}
	return out, nil
}

// legacyHashKey says whether the KG has a change applied and no record that it was moved to the hash key of the installation (kg_hash_key).
func (s *Store) legacyHashKey(ctx context.Context, sh *shard, kg graph.KGID) (bool, error) {
	head, err := s.Head(ctx, kg)
	if err != nil || head.AppliedSeq == 0 {
		return false, err
	}
	var moved bool
	err = sh.tx(ctx, migrationRole, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM kg_hash_key WHERE kg_id = $1 AND gen > 1)`, kg.String()).Scan(&moved)
	})
	return !moved, err
}
