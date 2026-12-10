package alert

import (
	"context"
	"slices"
	"time"
)

// What the store of the alerts forgets (ADR-0219): the issues of a KG that is gone, and the issues that were resolved a long time ago, each with its occurrences,
// members, silences and hand-overs. An issue that is open is never forgotten by age.

// Keeper is the part of a Store that forgets (both stores of this unit have it).
type Keeper interface {
	// KGsKept gives the ids of the KGs the store holds an issue of.
	KGsKept(ctx context.Context) ([]string, error)
	// ForgetKG removes every issue of a KG with what belongs to it, and says how many issues it removed.
	ForgetKG(ctx context.Context, kg string) (int64, error)
	// Prune removes the issues whose last occurrence was resolved before the time. It stops after a number of batches, and more says that there may be issues
	// that are due.
	Prune(ctx context.Context, resolvedBefore time.Time) (removed int64, more bool, err error)
}

// DefaultKeepResolved is how long an issue that was resolved is kept (an assumption, defaults.md): long enough to see that it came back and what was done.
const DefaultKeepResolved = 180 * 24 * time.Hour

var _ Keeper = (*Mem)(nil)

// KGsKept implements Keeper.
func (m *Mem) KGsKept(context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, is := range m.issues {
		seen[is.KG] = true
	}
	out := make([]string, 0, len(seen))
	for kg := range seen {
		out = append(out, kg)
	}
	slices.Sort(out)
	return out, nil
}

// drop removes an issue with what belongs to it. The caller holds the lock.
func (m *Mem) drop(id string) {
	delete(m.issues, id)
	delete(m.occ, id)
	delete(m.members, id)
	m.silences = slices.DeleteFunc(m.silences, func(s Silence) bool { return s.IssueID == id })
	m.deliveries = slices.DeleteFunc(m.deliveries, func(d *Delivery) bool { return d.IssueID == id })
}

// ForgetKG implements Keeper.
func (m *Mem) ForgetKG(_ context.Context, kg string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, is := range m.issues {
		if is.KG == kg {
			m.drop(id)
			n++
		}
	}
	return n, nil
}

// Prune implements Keeper.
func (m *Mem) Prune(_ context.Context, resolvedBefore time.Time) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, is := range m.issues {
		if is.State != StateResolved {
			continue
		}
		last := time.Time{}
		open := false
		for _, o := range m.occ[id] {
			if o.ResolvedAt == nil {
				open = true
			} else if o.ResolvedAt.After(last) {
				last = *o.ResolvedAt
			}
		}
		if !open && last.Before(resolvedBefore) {
			m.drop(id)
			n++
		}
	}
	return n, false, nil
}
