package pgstore

import (
	"context"
	"database/sql"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The standard model a row of the record of definitions was written with (migration 0015, ADR-0164). A release may change the
// standard model by its labels alone, so that its hash changes and the shape of a KG does not; with the same definition set, the
// order of a server against a KG is then told by the standard model the KG's row was written with, against the records of the
// releases this build holds (pgschema.Releases) and its own standard model: its own is the same, the one of a release before it is behind the
// server, and one it does not know is ahead (a newer build wrote the row). Every row this store writes says its standard model.

// buildStandard is the hash of the standard model of this build, read once.
var buildStandard = sync.OnceValues(func() (kernel.Hash, error) {
	reg, err := model.LoadStandard()
	if err != nil {
		return kernel.Hash{}, err
	}
	return reg.Hash(), nil
})

// releasedStandards are the hashes of the standard models of the releases this build holds the records of, read once. A record that
// cannot be read gives none (and the test of the records fails): a row of a release is then judged as one of a build this one does not
// know, which never moves a KG.
var releasedStandards = sync.OnceValue(func() map[kernel.Hash]bool {
	out := map[kernel.Hash]bool{}
	releases, err := pgschema.Releases()
	if err != nil {
		return out
	}
	for _, r := range releases {
		if h, err := r.StandardHash(); err == nil {
			out[h] = true
		}
	}
	return out
})

// knownStandards are the standard models this build can place in order: the releases it holds the records of, and its own. A build
// carries its own standard model, so it needs no record of itself; a record is for the builds before it. Its own is the newest of
// them, since a build holds only the records of releases that are not after it. A row that says another one was written by a build this
// one does not know, which is a newer build (a development build between two releases leaves no record, so the rule has no better
// reading). An unreleased build then needs no record for another build to place it before itself.
var knownStandards = sync.OnceValue(func() map[kernel.Hash]bool {
	out := map[kernel.Hash]bool{}
	for h := range releasedStandards() {
		out[h] = true
	}
	if h, err := buildStandard(); err == nil {
		out[h] = true
	}
	return out
})

// standard is the hash of the standard model the registry of m is built on: Standard, or this build's.
func (m SchemaModel) standard() kernel.Hash {
	if m.Standard != (kernel.Hash{}) {
		return m.Standard
	}
	h, _ := buildStandard()
	return h
}

// writing is what a KG writes with, with the standard model it was written with: the hash a row says (recorded), or for a KG without a
// row the hash it was made with, which is the hash of a standard model when the KG was made from the set 0 by a build that holds no
// definitions (and of no standard model otherwise).
type writing struct {
	graph.DefinitionEvent
	standard kernel.Hash
	recorded bool
}

// writingWith is what a KG writes with: the last row and its standard model (has false when there is none), or the set 0 of made.
func writingWith(last graph.DefinitionEvent, std kernel.Hash, has bool, made kernel.Hash, m SchemaModel) writing {
	if has {
		return writing{DefinitionEvent: writingOf(last, true, made, m), standard: std, recorded: std != (kernel.Hash{})}
	}
	return writing{DefinitionEvent: writingOf(last, false, made, m), standard: made}
}

// legacyWriting is a row without its standard model (a row written before migration 0015, or one given by a caller that has none), or
// the set 0 of the hash a KG was made with.
func legacyWriting(kg graph.DefinitionEvent) writing {
	if kg.Ordinal == 0 {
		return writing{DefinitionEvent: kg, standard: kg.SetHash}
	}
	return writing{DefinitionEvent: kg}
}

// orderBy is the order of the server against what the KG writes with (ADR-0142 decision 12, ADR-0164): the same model is the same; the
// number of the set comes next; with the same number, the standard model of the row against the server's own and the releases it holds:
// one of a release before the server is behind it (the server is ahead), and one a row says and the server does not know is of a newer
// build (the server is behind). A row that says nothing, a KG without a row made from a hash that is no standard model this build knows,
// and a row of the server's own standard model (definitions of two stores with one number) are judged by the shape as before (orderOf).
func orderBy(w writing, m SchemaModel, rel pgschema.Relation, shapeModel string) order {
	if w.ModelHash == m.Registry.Hash() || w.SetNo != m.DefinitionSetNo {
		return orderOf(w.DefinitionEvent, m, rel, shapeModel)
	}
	own := m.standard()
	switch {
	case w.standard == (kernel.Hash{}) || w.standard == own:
	case knownStandards()[w.standard]:
		return orderAhead
	case w.recorded:
		return orderBehind
	}
	return orderOf(w.DefinitionEvent, m, rel, shapeModel)
}

// lastWriting reads the last row of the record of a KG with its standard model; has is false when there is none.
func lastWriting(ctx context.Context, tx *sql.Tx, kg graph.KGID) (ev graph.DefinitionEvent, std kernel.Hash, has bool, err error) {
	row := tx.QueryRowContext(ctx, `SELECT `+definitionColumns+`, standard_hash FROM kg_definition_event WHERE kg_id = $1 ORDER BY ordinal DESC LIMIT 1`, kg.String())
	var raw []byte
	ev, err = scanDefinition(row, &raw)
	switch {
	case isNoRows(err):
		return graph.DefinitionEvent{}, kernel.Hash{}, false, nil
	case err != nil:
		return ev, kernel.Hash{}, false, err
	case raw == nil:
		return ev, kernel.Hash{}, true, nil
	}
	std, err = hashOf(raw)
	return ev, std, err == nil, err
}

// writingNow reads what a KG writes with now (made is what it was made with) in the transaction.
func writingNow(ctx context.Context, tx *sql.Tx, kg graph.KGID, made kernel.Hash, m SchemaModel) (writing, error) {
	last, std, has, err := lastWriting(ctx, tx, kg)
	if err != nil {
		return writing{}, err
	}
	return writingWith(last, std, has, made, m), nil
}

// insertDefinition writes a row of the record of the definitions of a KG with the standard model it is written with.
func insertDefinition(ctx context.Context, tx *sql.Tx, kg graph.KGID, ev graph.DefinitionEvent, std kernel.Hash, what string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO kg_definition_event (kg_id, `+definitionColumns+`, standard_hash) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		kg.String(), ev.Ordinal, ev.SetNo, hashBytes(ev.SetHash), hashBytes(ev.ModelHash), ev.FromSeq, ev.Generation, string(ev.Cause), pgTime(ev.At), hashBytes(std))
	return dbErr(err, what)
}
