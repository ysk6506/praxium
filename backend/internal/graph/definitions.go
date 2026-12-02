package graph

import (
	"context"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// DefinitionCause is why a KG moved to the definitions it writes with (ADR-0142 decisions 10 and 20).
type DefinitionCause string

// The two causes: a server that follows the head of the main branch, and a person who takes a KG back to the
// definitions of an older program.
const (
	DefinitionsFollow DefinitionCause = "follow"
	DefinitionsAccept DefinitionCause = "accept"
)

// Valid reports whether c is one of the two causes.
func (c DefinitionCause) Valid() bool { return c == DefinitionsFollow || c == DefinitionsAccept }

// DefinitionEvent is one row of the record of the definitions a KG writes with (kg_definition_event, ADR-0142
// decision 7). The last row is what the KG writes with now; a KG without a row writes with what it was made with
// (KG.DefinitionSetHash of CreateKG). The rows are kept as they are through a restore and an abandon.
type DefinitionEvent struct {
	// Ordinal is 1 for the first row of a KG and goes up by one.
	Ordinal int
	// SetNo is the number of the definition set D-n; 0 is the empty head (the standard model only).
	SetNo int64
	// SetHash is the effective hash of the set: what versions sealed from FromSeq on carry.
	SetHash kernel.Hash
	// ModelHash is the hash of the registry the set builds.
	ModelHash kernel.Hash
	// FromSeq is the first change number written with the set: the applied change number of the head plus one.
	FromSeq int64
	// Generation is the generation of the KG when the row was written.
	Generation int
	Cause      DefinitionCause
	At         time.Time
}

// AdoptRequest asks a store to move the definitions a KG writes with. Only the holder of the KG's lease may: the
// definitions change under the lease alone, so every write made under one lease is of one definition set.
type AdoptRequest struct {
	KG        KGID
	Lease     Lease
	SetNo     int64
	SetHash   kernel.Hash
	ModelHash kernel.Hash
	Cause     DefinitionCause
	Now       time.Time
}

// Check refuses a request that cannot be written: no KG, a negative set number, a hash that is zero, or an unknown cause.
func (r AdoptRequest) Check() error {
	if r.KG.IsZero() || r.SetNo < 0 || r.SetHash == (kernel.Hash{}) || r.ModelHash == (kernel.Hash{}) || !r.Cause.Valid() {
		return kernel.Errorf(kernel.CodeInvalidValue, "moving the definitions of a KG needs the KG, a set number of 0 or more, "+
			"the hash of the set and of its model, and a cause of follow or accept")
	}
	return nil
}

// Changes reports whether r moves the KG away from what it writes with now: the last row (has false when there is none)
// or, without one, the set 0 whose hash and model hash are made, the hash the KG was made with. The cause does not count:
// a request for the definitions the KG has writes nothing.
func (r AdoptRequest) Changes(last DefinitionEvent, has bool, made kernel.Hash) bool {
	if !has {
		last = DefinitionEvent{SetHash: made, ModelHash: made}
	}
	return r.SetNo != last.SetNo || r.SetHash != last.SetHash || r.ModelHash != last.ModelHash
}

// Event is the row that r writes as the ordinal-th of the KG, at its generation and with its head at appliedSeq.
func (r AdoptRequest) Event(ordinal, generation int, appliedSeq int64) DefinitionEvent {
	return DefinitionEvent{Ordinal: ordinal, SetNo: r.SetNo, SetHash: r.SetHash, ModelHash: r.ModelHash, FromSeq: appliedSeq + 1,
		Generation: generation, Cause: r.Cause, At: r.Now}
}

// DefinitionCatalog is the part of the storage port that keeps what a KG writes with (ADR-0142 decisions 7, 11 and 13,
// ADR-0144). Every adapter that the conformance suite checks implements it beside Store; ScratchStore and the stores of
// the unit tests do not, which is why it is not part of Store.
type DefinitionCatalog interface {
	// AdoptDefinitions writes a row to the record when the request changes what the KG writes with, and nothing when it
	// does not. It needs the request's lease to be the KG's, alive at Now (CodeLeaseLost), with an engine not older than the
	// applied one (CodeSemanticTooLow), and no chunked apply to be half done (CodeApplyInProgress). It returns the KG,
	// whose DefinitionSetHash is the hash of the last row.
	AdoptDefinitions(ctx context.Context, req AdoptRequest) (KG, error)
	// DefinitionEvents lists the record of a KG by ordinal.
	DefinitionEvents(ctx context.Context, id KGID) ([]DefinitionEvent, error)
}

// LeaseDefinitionsDiffer is the refusal of a lease request whose DefinitionSetHash is set and is not the hash the KG
// writes with now (ADR-0142 decision 11).
func LeaseDefinitionsDiffer(req LeaseRequest, current kernel.Hash) error {
	if req.DefinitionSetHash == (kernel.Hash{}) || req.DefinitionSetHash == current {
		return nil
	}
	return kernel.Errorf(CodeLeaseDefinitionsDiffer, "KG %s writes with the definition set %s, the request has %s", req.KG,
		current.String()[:12], req.DefinitionSetHash.String()[:12])
}
