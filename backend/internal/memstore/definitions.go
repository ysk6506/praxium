package memstore

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// AdoptDefinitions implements graph.DefinitionCatalog: under the KG's lease, a row of the record when the request changes
// what the KG writes with. The KG's DefinitionSetHash follows the last row, so a version sealed afterwards carries it.
func (s *Store) AdoptDefinitions(_ context.Context, req graph.AdoptRequest) (graph.KG, error) {
	if err := req.Check(); err != nil {
		return graph.KG{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.state(req.KG)
	if err != nil {
		return graph.KG{}, err
	}
	if err := st.held(req.Lease, req.Now); err != nil {
		return graph.KG{}, err
	}
	if st.head.Open() {
		return graph.KG{}, kernel.Errorf(graph.CodeApplyInProgress, "a chunked apply of KG %s is half done: end it before the definitions move", req.KG)
	}
	last, has := st.lastDefinition()
	// without a row, the KG's hash is still the one it was made with
	if !req.Changes(last, has, st.kg.DefinitionSetHash) {
		return st.kg, nil
	}
	ev := req.Event(len(st.defs)+1, st.kg.Generation, st.head.AppliedSeq)
	if err := s.persist(kindAdopt, wAdopt{KG: req.KG.String(), Event: ev}); err != nil {
		return graph.KG{}, err
	}
	st.adopt(ev)
	s.maybeCheckpoint()
	return st.kg, nil
}

// DefinitionEvents implements graph.DefinitionCatalog.
func (s *Store) DefinitionEvents(_ context.Context, id graph.KGID) ([]graph.DefinitionEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, err := s.state(id)
	if err != nil {
		return nil, err
	}
	return append([]graph.DefinitionEvent(nil), st.defs...), nil
}

// lastDefinition is the last row of the record, and false when there is none.
func (st *kgState) lastDefinition() (graph.DefinitionEvent, bool) {
	if len(st.defs) == 0 {
		return graph.DefinitionEvent{}, false
	}
	return st.defs[len(st.defs)-1], true
}

// adopt appends a row and makes its hash the one the KG writes with.
func (st *kgState) adopt(ev graph.DefinitionEvent) {
	st.defs = append(st.defs, ev)
	st.kg.DefinitionSetHash = ev.SetHash
}

// replayAdopt plays a record of AdoptDefinitions. Its row must be the next of the KG.
func (s *Store) replayAdopt(rec []byte) error {
	var w wAdopt
	if err := decodeRecord(rec, &w); err != nil {
		return err
	}
	d := &ids{}
	st, err := s.state(d.kg(w.KG))
	if err != nil || d.err != nil {
		return firstErr(d.err, err)
	}
	if w.Event.Ordinal != len(st.defs)+1 || !w.Event.Cause.Valid() {
		return kernel.Errorf(kernel.CodeInvalidValue, "a journal record moves the definitions of KG %s as its row %d (cause %q), wanted row %d",
			w.KG, w.Event.Ordinal, w.Event.Cause, len(st.defs)+1)
	}
	st.adopt(w.Event)
	return nil
}
