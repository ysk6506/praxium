package duplicates

import (
	"context"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// ScanState is where the scan of a KG is: the change number up to which the changes were seen.
type ScanState struct {
	Watermark int64
	Passes    int64
	Shared    int64
	Conflicts int64
}

// Store keeps the candidates and the state of the scan of the KGs. An adapter keeps them in a database; the memory store is for tests and for the
// reference. Upsert keeps what a person decided: a candidate that is decided stays decided and keeps its decision.
type Store interface {
	Upsert(ctx context.Context, kg graph.KGID, c Candidate) error
	Get(ctx context.Context, kg graph.KGID, id string) (Candidate, bool, error)
	// List lists the candidates that match, in the order of the score and then of the id, after the id, up to limit.
	List(ctx context.Context, kg graph.KGID, f Filter, after string, limit int) ([]Candidate, error)
	// Decide records what a person decided of a pair, whether or not it is a candidate (a pair a person decided is not shown again).
	Decide(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, decision string) error
	Decision(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID) (string, error)
	State(ctx context.Context, kg graph.KGID) (ScanState, error)
	SetState(ctx context.Context, kg graph.KGID, s ScanState) error
}

// MemStore is the store in memory.
type MemStore struct {
	mu        sync.Mutex
	cands     map[graph.KGID]map[string]Candidate
	decisions map[graph.KGID]map[string]string
	states    map[graph.KGID]ScanState
}

// NewMemStore makes an empty store.
func NewMemStore() *MemStore {
	return &MemStore{cands: map[graph.KGID]map[string]Candidate{}, decisions: map[graph.KGID]map[string]string{}, states: map[graph.KGID]ScanState{}}
}

// Upsert implements Store.
func (m *MemStore) Upsert(_ context.Context, kg graph.KGID, c Candidate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cands[kg] == nil {
		m.cands[kg] = map[string]Candidate{}
	}
	if old, ok := m.cands[kg][c.ID]; ok {
		c.FirstSeq = old.FirstSeq
		if old.State == StateDecided {
			c.State, c.Decision = old.State, old.Decision
		}
	}
	if d := m.decisions[kg][c.ID]; d != "" {
		c.State, c.Decision = StateDecided, d
	}
	m.cands[kg][c.ID] = c
	return nil
}

// Get implements Store.
func (m *MemStore) Get(_ context.Context, kg graph.KGID, id string) (Candidate, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cands[kg][id]
	return c, ok, nil
}

// List implements Store.
func (m *MemStore) List(_ context.Context, kg graph.KGID, f Filter, after string, limit int) ([]Candidate, error) {
	m.mu.Lock()
	var all []Candidate
	for _, c := range m.cands[kg] {
		if f.matches(c) {
			all = append(all, c)
		}
	}
	m.mu.Unlock()
	sortCandidates(all)
	start := 0
	if after != "" {
		for i, c := range all {
			if c.ID == after {
				start = i + 1
			}
		}
	}
	all = all[start:]
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// Decide implements Store.
func (m *MemStore) Decide(_ context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, decision string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := CandidateID(typeID, a, b)
	if m.decisions[kg] == nil {
		m.decisions[kg] = map[string]string{}
	}
	if decision == "" {
		delete(m.decisions[kg], id)
	} else {
		m.decisions[kg][id] = decision
	}
	if c, ok := m.cands[kg][id]; ok {
		c.State, c.Decision = StateOpen, ""
		if decision != "" {
			c.State, c.Decision = StateDecided, decision
		}
		m.cands[kg][id] = c
	}
	return nil
}

// Decision implements Store.
func (m *MemStore) Decision(_ context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.decisions[kg][CandidateID(typeID, a, b)], nil
}

// State implements Store.
func (m *MemStore) State(_ context.Context, kg graph.KGID) (ScanState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.states[kg], nil
}

// SetState implements Store.
func (m *MemStore) SetState(_ context.Context, kg graph.KGID, s ScanState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.states[kg] = s
	return nil
}
