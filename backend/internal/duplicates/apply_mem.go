package duplicates

import (
	"context"
	"sort"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// MemLedger is the ledger in memory, for tests and for a reference: it keeps the records and the states and moves no index (a memory KG has none).
type MemLedger struct {
	mu      sync.Mutex
	records map[string]MergeRecord
	applies map[string]MemApply
	marked  map[string]bool
}

// MemApply is how far the application of a pair is.
type MemApply struct {
	State    string
	Problems []ApplyProblem
}

// NewMemLedger makes an empty ledger.
func NewMemLedger() *MemLedger {
	return &MemLedger{records: map[string]MergeRecord{}, applies: map[string]MemApply{}, marked: map[string]bool{}}
}

// Records implements Ledger.
func (m *MemLedger) Records(context.Context, graph.KGID) ([]MergeRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MergeRecord, 0, len(m.records))
	for _, r := range m.records {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Absorbed < out[j].Absorbed })
	return out, nil
}

// Merged implements Ledger.
func (m *MemLedger) Merged(_ context.Context, _ graph.KGID, rec MergeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec.State = MergeMerged
	// the survivor is a live object, so a merge that says it went into another is over (ADR-0265)
	if old, ok := m.records[rec.Survivor]; ok && old.State == MergeMerged {
		old.State, old.SplitSeq, old.Recomputed = MergeSplit, rec.MergeSeq, true
		m.records[rec.Survivor] = old
	}
	m.records[rec.Absorbed] = rec
	return nil
}

// Split implements Ledger.
func (m *MemLedger) Split(_ context.Context, _ graph.KGID, absorbed string, seq int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.records[absorbed]
	rec.State, rec.SplitSeq = MergeSplit, seq
	m.records[absorbed] = rec
	return nil
}

// Recontext implements Ledger: a memory KG has no index.
func (m *MemLedger) Recontext(_ context.Context, _ graph.KGID, rec MergeRecord, _ KeyRules) (RecontextResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.records[rec.Absorbed]; ok {
		cur.Recontexted = true
		m.records[rec.Absorbed] = cur
	}
	return RecontextResult{}, nil
}

// MarkScope implements Ledger: a memory KG keeps no record of the records that stand under objects.
func (m *MemLedger) MarkScope(context.Context, graph.KGID, []MergeRecord) error { return nil }

// Recomputed implements Ledger.
func (m *MemLedger) Recomputed(_ context.Context, _ graph.KGID, recs []MergeRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range recs {
		if cur, ok := m.records[r.Absorbed]; ok && cur.State == r.State && cur.MergeSeq == r.MergeSeq {
			cur.Recomputed = true
			m.records[r.Absorbed] = cur
		}
	}
	for _, rec := range m.records {
		if !rec.Recomputed {
			return nil
		}
	}
	for k, a := range m.applies {
		if a.State == ApplyRunning {
			a.State = ApplyApplied
			m.applies[k] = a
		}
	}
	return nil
}

// Born implements Ledger.
func (m *MemLedger) Born(ctx context.Context, kg graph.KGID, rec MergeRecord) (bool, error) {
	return true, m.Merged(ctx, kg, rec)
}

// Unfed implements Ledger: a memory KG keeps no record of the records that stand under objects.
func (m *MemLedger) Unfed(context.Context, graph.KGID, []string) ([]string, error) { return nil, nil }

// HeldLines implements Ledger: a memory KG has no index.
func (m *MemLedger) HeldLines(context.Context, graph.KGID, MergeRecord, []string) ([]HeldLine, error) {
	return nil, nil
}

// SetKeys implements Ledger: a memory KG has no index.
func (m *MemLedger) SetKeys(context.Context, graph.KGID, MergeRecord, []LateLine) error { return nil }

// MoveLinkRefs implements Ledger: a memory KG keeps no record of the records that stand under links.
func (m *MemLedger) MoveLinkRefs(context.Context, graph.KGID, []LinkMove) error { return nil }

// KeyHolders implements Ledger: a memory KG has no index.
func (m *MemLedger) KeyHolders(context.Context, graph.KGID, int, []string) ([]string, error) {
	return nil, nil
}

// SetApply implements Ledger.
func (m *MemLedger) SetApply(_ context.Context, _ graph.KGID, k ApplyKey, state string, problems []ApplyProblem) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := PairKey(k.A.String(), k.B.String())
	if state == "" {
		delete(m.applies, key)
		return nil
	}
	m.applies[key] = MemApply{State: state, Problems: problems}
	return nil
}

// MarkMergedWithoutDecision implements Ledger.
func (m *MemLedger) MarkMergedWithoutDecision(_ context.Context, _ graph.KGID, _ string, a, b graph.ObjectID, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.marked[PairKey(a.String(), b.String())] = on
	return nil
}

// Apply is the state of a pair.
func (m *MemLedger) Apply(a, b graph.ObjectID) MemApply {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applies[PairKey(a.String(), b.String())]
}

// Undecided says whether the pair is marked as merged without a decision.
func (m *MemLedger) Undecided(a, b graph.ObjectID) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.marked[PairKey(a.String(), b.String())]
}

// StaticDecisions is a fixed list of rows, for tests: Set puts in the rows the definitions would hold.
type StaticDecisions struct {
	mu   sync.Mutex
	rows []Decision
}

// Set replaces the rows.
func (s *StaticDecisions) Set(rows ...Decision) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = rows
}

// Rows implements Decisions.
func (s *StaticDecisions) Rows(context.Context) ([]Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Decision(nil), s.rows...), nil
}
