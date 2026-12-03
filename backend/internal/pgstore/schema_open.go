package pgstore

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The conditions on which a KG is opened (ADR-0142 decision 9, ADR-0149). The physical shape of a KG (the manifest of its record)
// only grows, and the definitions it writes with (kg_definition_event) move under its lease; so a server opens a KG by inclusion and
// not by sameness:
//
//   - A read needs the storage schema of this build's generator and a shape and a model that do not conflict: either may hold more
//     than the other (an attribute the server does not know is skipped by the readers; one the shape has no place for yet has no value).
//   - A write needs, besides, a shape that holds the model of the writer (every value it writes has a place), and the model of the
//     writer to be the model of the definitions the KG writes with. That the definition sets are the same is the lease's to check
//     (ADR-0144); this judgement is about the shape and the model.
//
// A refusal is CodeSchemaMismatch with a reason (ADR-0142 decision 24) and a message that says what comes next.

// The reasons of a refusal (MismatchReason).
const (
	// ReasonServerBehind: the KG writes with definitions ahead of the server's. Reads go on; the server does not write until it holds
	// those definitions.
	ReasonServerBehind = "server_behind"
	// ReasonNotAdditive: the shape and the model cannot hold one another (an attribute of another value kind or place).
	ReasonNotAdditive = "not_additive"
	// ReasonGeneratorAhead: the shape was made by a newer build.
	ReasonGeneratorAhead = "generator_ahead"
	// ReasonGeneratorBehind: the shape was made by an older build and has not been brought up to this one (a server does it when it
	// starts). The readers of this build read the tables of its own generator only (ADR-0101 moved the values).
	ReasonGeneratorBehind = "generator_behind"
	// ReasonFollowPending: the server is ahead of the KG and has not finished following: the shape has no place yet for the server's
	// model, or the KG still writes with the definitions before (they move once its lease is free).
	ReasonFollowPending = "follow_pending"
)

// MismatchError is a refusal of CodeSchemaMismatch with its reason.
type MismatchError struct {
	Reason string
	err    *kernel.Error
}

// Error implements error.
func (e *MismatchError) Error() string { return e.err.Error() }

// Unwrap gives the kernel error that carries the code.
func (e *MismatchError) Unwrap() error { return e.err }

// MismatchReason gives the reason, for a reader of the error that does not know this unit (the reading of the KGs maps it to the problem
// of REST by this method, ADR-0152).
func (e *MismatchError) MismatchReason() string { return e.Reason }

func mismatch(reason, format string, args ...any) error {
	return &MismatchError{Reason: reason, err: kernel.Errorf(CodeSchemaMismatch, format, args...)}
}

// MismatchReason is the reason of a refusal of CodeSchemaMismatch, or "" when err is not one or names none (CheckSchemaMatch, the
// test of "made from this very model", names none).
func MismatchReason(err error) string {
	var m *MismatchError
	if errors.As(err, &m) {
		return m.Reason
	}
	return ""
}

// plainOf is the message of an error without its code.
func plainOf(err error) string {
	var ke *kernel.Error
	if errors.As(err, &ke) {
		return ke.Message
	}
	return err.Error()
}

// order is where the server stands against the definitions a KG writes with (ADR-0142 decision 12).
type order int

const (
	orderSame order = iota
	orderAhead
	orderBehind
)

// orderOf is the order of the server against the KG by the shape: the same model is the same; otherwise the number of the definition set
// decides, and with the same number (the programs differ) the inclusion of the models. orderBy asks it when the standard model the KG was
// written with does not tell (ADR-0164). The model the KG writes with is known by its hash only,
// and the shape holds it, so the server's plan is compared with the shape: a plan that has what the shape lacks is ahead; one that the
// shape holds is ahead only when the shape was last brought to it (the record has its hash: only a server that is not behind adds to
// the shape), and behind otherwise.
func orderOf(kg graph.DefinitionEvent, m SchemaModel, rel pgschema.Relation, shapeModel string) order {
	held := m.Registry.Hash()
	switch {
	case kg.ModelHash == held:
		return orderSame
	case kg.SetNo < m.DefinitionSetNo:
		return orderAhead
	case kg.SetNo > m.DefinitionSetNo:
		return orderBehind
	case rel == pgschema.RelNarrower || rel == pgschema.RelApart || shapeModel == held.String():
		return orderAhead
	}
	return orderBehind
}

// writingOf is what a KG writes with: the last row of its record, or (none) the set 0 of the hash it was made with. The model of
// that set is the registry of m when m is the model of the set (a KG is made only from the model of its set, ADR-0145), and the hash
// itself otherwise (the convention of ADR-0144: a set with no items is the hash of its registry).
func writingOf(last graph.DefinitionEvent, has bool, made kernel.Hash, m SchemaModel) graph.DefinitionEvent {
	if has {
		return last
	}
	model := made
	if m.Registry != nil && m.definitionSet() == made {
		model = m.Registry.Hash()
	}
	return graph.DefinitionEvent{SetHash: made, ModelHash: model}
}

// modelManifest is the manifest of the plan of the model for the KG of the record.
func modelManifest(rec SchemaRecord, m SchemaModel) (pgschema.Manifest, error) {
	if _, err := hashesOfModel(m); err != nil {
		return pgschema.Manifest{}, err
	}
	return pgschema.ManifestOf(m.Registry, m.Search, rec.KGNo)
}

// generatorFits refuses a shape of another generator than this build's.
func generatorFits(rec SchemaRecord) error {
	switch {
	case rec.GeneratorVersion > pgschema.GeneratorVersion:
		return mismatch(ReasonGeneratorAhead, "the storage schema of the KG %s was made by a newer build (generator %d, this build has %d); "+
			"use a build of that generator or a newer one", rec.KG, rec.GeneratorVersion, pgschema.GeneratorVersion)
	case rec.GeneratorVersion < pgschema.GeneratorVersion:
		return mismatch(ReasonGeneratorBehind, "the storage schema of the KG %s was made by an older build (generator %d, this build has %d); "+
			"a server of this build brings it up when it starts: start one, or read in its log why it left the KG", rec.KG, rec.GeneratorVersion,
			pgschema.GeneratorVersion)
	}
	return nil
}

// CheckSchemaRead is the judgement of a read (ADR-0149): nil when the storage schema of the record is of this build's generator and
// it and the plan of the model do not conflict; otherwise CodeSchemaMismatch with the reason. It is a pure function of the record and
// the model.
func CheckSchemaRead(rec SchemaRecord, m SchemaModel) error {
	plan, err := modelManifest(rec, m)
	if err != nil {
		return err
	}
	_, err = judge(rec, plan)
	return err
}

// CheckSchemaWrite is the judgement of a write (ADR-0149): the judgement of a read, a shape that holds the plan of the model, and the
// model of the definitions the KG writes with (kg, writingOf) that is the writer's; otherwise CodeSchemaMismatch with the reason. It
// is a pure function of the record, the model and the definitions.
//
// The definitions kg carry no standard model: a row is judged as a row written before migration 0015, and a KG without a row (Ordinal
// 0) by the hash it was made with (ADR-0164).
func CheckSchemaWrite(rec SchemaRecord, m SchemaModel, kg graph.DefinitionEvent) error {
	plan, err := modelManifest(rec, m)
	if err != nil {
		return err
	}
	return judgeWrite(rec, plan, m, legacyWriting(kg))
}

// judge is the judgement of a read on the plan of the model, and the relation it found.
func judge(rec SchemaRecord, plan pgschema.Manifest) (pgschema.Relation, error) {
	if err := generatorFits(rec); err != nil {
		return pgschema.RelConflict, err
	}
	rel, err := pgschema.Relate(rec.Manifest, plan)
	if rel == pgschema.RelConflict {
		return rel, mismatch(ReasonNotAdditive, "the storage schema of the KG %s and the model the server holds conflict (%s); the KG is neither "+
			"read nor written by this server: hold a model that fits the KG, or make the KG again from the model", rec.KG, plainOf(err))
	}
	return rel, nil
}

// judgeWrite is the judgement of a write on the plan of the model.
func judgeWrite(rec SchemaRecord, plan pgschema.Manifest, m SchemaModel, kg writing) error {
	rel, err := judge(rec, plan)
	if err != nil {
		return err
	}
	// a server behind the KG is told so first: it does not add its model to the shape (notBehind), so the shape waits for nothing
	order := orderBy(kg, m, rel, rec.RegistryHash)
	if order != orderBehind && (rel == pgschema.RelNarrower || rel == pgschema.RelApart) {
		return mismatch(ReasonFollowPending, "the storage schema of the KG %s has no place yet for the model the server holds (%s); reads go on, "+
			"and writes wait until the server adds it to the schema (it does when it follows the definitions)", rec.KG, plainOf(pgschema.Covers(rec.Manifest, plan)))
	}
	switch order {
	case orderAhead:
		return mismatch(ReasonFollowPending, "the KG %s writes with older definitions (D-%d) than the server holds (D-%d, another model); reads go on, "+
			"and writes wait until the server moves the KG to its definitions (it does when the lease of the KG is free)", rec.KG, kg.SetNo, m.DefinitionSetNo)
	case orderBehind:
		return mismatch(ReasonServerBehind, "the KG %s writes with definitions ahead of the server (D-%d, another model; the server holds D-%d); "+
			"reads go on, and this server does not write to it until it holds those definitions", rec.KG, kg.SetNo, m.DefinitionSetNo)
	}
	return nil
}

// open is how an access is used: a read or a write.
type open int

const (
	forRead open = iota
	forWrite
)

// WriteRefusal is the judgement of a write of this server to the KG now (ADR-0149): nil when the server may write, otherwise why not
// (CodeSchemaMismatch with its reason, or the error of a KG that cannot be opened). It writes nothing. A server that follows the head
// reads it before it moves the definitions of the KG (ADR-0152): follow_pending says the server is ahead, nil that the model is the same.
func (s *Store) WriteRefusal(ctx context.Context, kg graph.KGID) error {
	_, err := s.opened(ctx, kg, forWrite)
	return err
}

// opened is the access to a KG for a read or a write, judged (ADR-0149). A write that the kept access refuses reads the record and
// the definitions again once before it is refused: they may have moved since the access was kept (another server added to the
// shape or moved the definitions).
func (s *Store) opened(ctx context.Context, kg graph.KGID, use open) (*kgAccess, error) {
	a, err := s.access(ctx, kg)
	if err != nil {
		return nil, err
	}
	if use == forRead {
		return a, a.readErr
	}
	if a.writeErr == nil {
		return a, nil
	}
	s.forget(kg)
	if a, err = s.access(ctx, kg); err != nil {
		return nil, err
	}
	return a, a.writeErr
}
