package duplicates

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// PassSummary says what the last pass of the scan of a KG did.
type PassSummary struct {
	At         time.Time
	Seen       int
	Candidates int
	Shared     int
	Conflicts  int
	Millis     int64
}

// ScanState is where the scan of a KG is: the change number up to which the changes were seen, what it did, the types whose candidates reached their
// limit, and the types a person asked to scan again from the start (the value is the id of the last object read, empty before the first).
type ScanState struct {
	Watermark  int64
	Passes     int64
	Shared     int64
	Conflicts  int64
	Last       PassSummary
	CapReached []string
	Rescans    map[string]string
}

// Store keeps the candidates and the state of the scan of the KGs. An adapter keeps them in a database; the memory store is for tests and for the
// reference. Upsert keeps what a person decided: a candidate that is decided stays decided and keeps its decision.
type Store interface {
	Upsert(ctx context.Context, kg graph.KGID, c Candidate) error
	Get(ctx context.Context, kg graph.KGID, id string) (Candidate, bool, error)
	// List lists the candidates that match, in the order of the score and then of the id, after the id, up to limit.
	List(ctx context.Context, kg graph.KGID, f Filter, after string, limit int) ([]Candidate, error)
	// Count counts the candidates that match, stopping at limit (a limit under 1 is none).
	Count(ctx context.Context, kg graph.KGID, f Filter, limit int) (int, error)
	// Decide records what a person decided of a pair, whether or not it is a candidate: a pair the scan never found gets a candidate of the verdict VerdictDecided,
	// so that the decision is kept and listed (a pair a person decided is not shown again). An empty decision opens the pair again.
	Decide(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, decision string) error
	Decision(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID) (string, error)
	// StaleExcept makes the open candidates of the object stale except those of keep (the candidates the scan has just found again), at the time given: an
	// object that was retired or merged, or whose evidence is gone, has no candidate left that is open.
	StaleExcept(ctx context.Context, kg graph.KGID, obj graph.ObjectID, keep []string, at time.Time) error
	// Purge lets go of the candidates that went stale before the time, and says how many.
	Purge(ctx context.Context, kg graph.KGID, before time.Time) (int, error)
	State(ctx context.Context, kg graph.KGID) (ScanState, error)
	SetState(ctx context.Context, kg graph.KGID, s ScanState) error
	// AskRescan puts the type to be scanned again from its first object; asking again for a type that is being scanned starts it over.
	AskRescan(ctx context.Context, kg graph.KGID, typeID string) error
	// SetRescan says how far the scan of the type has got (the id of the last object read), or that it is done. SetState leaves the rescans alone, so a
	// person who asks while a pass runs is not forgotten.
	SetRescan(ctx context.Context, kg graph.KGID, typeID, after string, done bool) error
}

// MemStore is the store in memory.
type MemStore struct {
	mu     sync.Mutex
	cands  map[graph.KGID]map[string]Candidate
	states map[graph.KGID]ScanState
}

// NewMemStore makes an empty store.
func NewMemStore() *MemStore {
	return &MemStore{cands: map[graph.KGID]map[string]Candidate{}, states: map[graph.KGID]ScanState{}}
}

func (m *MemStore) of(kg graph.KGID) map[string]Candidate {
	if m.cands[kg] == nil {
		m.cands[kg] = map[string]Candidate{}
	}
	return m.cands[kg]
}

// Upsert implements Store.
func (m *MemStore) Upsert(_ context.Context, kg graph.KGID, c Candidate) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := m.of(kg)
	if old, ok := all[c.ID]; ok {
		c.FirstSeq = old.FirstSeq
		if old.State == StateDecided {
			c.State, c.Decision = old.State, old.Decision
		}
	}
	if c.State != StateStale {
		c.StaleAt = time.Time{}
	}
	all[c.ID] = c
	return nil
}

// Get implements Store.
func (m *MemStore) Get(_ context.Context, kg graph.KGID, id string) (Candidate, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.cands[kg][id]
	return c, ok, nil
}

func (m *MemStore) matching(kg graph.KGID, f Filter) []Candidate {
	m.mu.Lock()
	var all []Candidate
	for _, c := range m.cands[kg] {
		if f.matches(c) {
			all = append(all, c)
		}
	}
	m.mu.Unlock()
	sortCandidates(all)
	return all
}

// List implements Store.
func (m *MemStore) List(_ context.Context, kg graph.KGID, f Filter, after string, limit int) ([]Candidate, error) {
	all := m.matching(kg, f)
	if after != "" {
		all = all[startAfter(all, f, after):]
	}
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

// startAfter is where a page that goes on after a candidate starts in the list: after the place of the score the page before ended at, or after the candidate itself;
// a candidate that is not in the list starts the list again.
func startAfter(all []Candidate, f Filter, after string) int {
	for i, c := range all {
		switch {
		case f.AfterScore != nil && (c.Score < *f.AfterScore || c.Score == *f.AfterScore && c.ID > after):
			return i
		case f.AfterScore == nil && c.ID == after:
			return i + 1
		}
	}
	if f.AfterScore == nil {
		return 0
	}
	return len(all)
}

// Count implements Store.
func (m *MemStore) Count(_ context.Context, kg graph.KGID, f Filter, limit int) (int, error) {
	n := len(m.matching(kg, f))
	if limit > 0 && n > limit {
		n = limit
	}
	return n, nil
}

// Decide implements Store.
func (m *MemStore) Decide(_ context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, decision string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, b = Pair(a, b)
	id := CandidateID(typeID, a, b)
	all := m.of(kg)
	c, ok := all[id]
	if !ok {
		if decision == "" {
			return nil
		}
		c = Candidate{ID: id, Type: typeID, A: a, B: b, Verdict: VerdictDecided}
	}
	if decision == "" && c.Verdict == VerdictDecided {
		delete(all, id)
		return nil
	}
	c.State, c.Decision = StateOpen, ""
	if decision != "" {
		c.State, c.Decision = StateDecided, decision
	}
	all[id] = c
	return nil
}

// Decision implements Store.
func (m *MemStore) Decision(_ context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cands[kg][CandidateID(typeID, a, b)].Decision, nil
}

// StaleExcept implements Store.
func (m *MemStore) StaleExcept(_ context.Context, kg graph.KGID, obj graph.ObjectID, keep []string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := map[string]bool{}
	for _, id := range keep {
		kept[id] = true
	}
	for id, c := range m.cands[kg] {
		if c.State == StateOpen && (c.A == obj || c.B == obj) && !kept[id] {
			c.State, c.StaleAt = StateStale, at
			m.cands[kg][id] = c
		}
	}
	return nil
}

// Purge implements Store.
func (m *MemStore) Purge(_ context.Context, kg graph.KGID, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, c := range m.cands[kg] {
		if c.State == StateStale && c.StaleAt.Before(before) {
			delete(m.cands[kg], id)
			n++
		}
	}
	return n, nil
}

// State implements Store.
func (m *MemStore) State(_ context.Context, kg graph.KGID) (ScanState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.states[kg].clone(), nil
}

// SetState implements Store.
func (m *MemStore) SetState(_ context.Context, kg graph.KGID, s ScanState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.Rescans = m.states[kg].Rescans
	m.states[kg] = s.clone()
	return nil
}

// SetRescan implements Store.
func (m *MemStore) SetRescan(_ context.Context, kg graph.KGID, typeID, after string, done bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[kg].clone()
	if s.Rescans == nil {
		s.Rescans = map[string]string{}
	}
	if done {
		delete(s.Rescans, typeID)
	} else {
		s.Rescans[typeID] = after
	}
	m.states[kg] = s
	return nil
}

// AskRescan implements Store.
func (m *MemStore) AskRescan(_ context.Context, kg graph.KGID, typeID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.states[kg].clone()
	if s.Rescans == nil {
		s.Rescans = map[string]string{}
	}
	s.Rescans[typeID] = ""
	m.states[kg] = s
	return nil
}

func (s ScanState) clone() ScanState {
	out := s
	out.CapReached = append([]string(nil), s.CapReached...)
	sort.Strings(out.CapReached)
	if s.Rescans != nil {
		out.Rescans = make(map[string]string, len(s.Rescans))
		for k, v := range s.Rescans {
			out.Rescans[k] = v
		}
	}
	return out
}
