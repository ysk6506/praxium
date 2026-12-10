package alert

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

// Mem is the memory store.
type Mem struct {
	mu         sync.Mutex
	cursor     int64
	cursorSet  bool
	issues     map[string]*Issue
	occ        map[string][]Occurrence
	members    map[string]map[[2]string]Member
	silences   []Silence
	nextSil    int64
	deliveries []*Delivery
	byKey      map[string]bool
	nextDel    int64
	beats      map[string]Beat
}

var _ Store = (*Mem)(nil)

// NewMem makes an empty memory store.
func NewMem() *Mem {
	return &Mem{issues: map[string]*Issue{}, occ: map[string][]Occurrence{}, members: map[string]map[[2]string]Member{}, byKey: map[string]bool{}, beats: map[string]Beat{}}
}

func micro(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// Cursor implements Store.
func (m *Mem) Cursor(context.Context) (int64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursor, m.cursorSet, nil
}

func (m *Mem) joined(id string) (Issue, bool) {
	is, ok := m.issues[id]
	if !ok {
		return Issue{}, false
	}
	out := *is
	list := m.occ[id]
	out.Occurrence = list[len(list)-1]
	return out, true
}

// Issue implements Store.
func (m *Mem) Issue(_ context.Context, id string) (Issue, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	is, ok := m.joined(id)
	return is, ok, nil
}

// Issues implements Store.
func (m *Mem) Issues(_ context.Context, q IssueQuery) ([]Issue, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Issue
	for id := range m.issues {
		is, _ := m.joined(id)
		if (q.KG == "" || is.KG == q.KG) && (q.State == "" || is.State == q.State) {
			out = append(out, is)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Occurrences implements Store.
func (m *Mem) Occurrences(_ context.Context, id string) ([]Occurrence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Occurrence(nil), m.occ[id]...), nil
}

// Members implements Store.
func (m *Mem) Members(_ context.Context, id string) ([]Member, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return sortedMembers(m.members[id]), nil
}

func sortedMembers(in map[[2]string]Member) []Member {
	out := make([]Member, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// IssuesOfMember implements Store.
func (m *Mem) IssuesOfMember(_ context.Context, kg, kind, id string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for iid, set := range m.members {
		if _, ok := set[[2]string{kind, id}]; ok && m.issues[iid].KG == kg && m.issues[iid].State == StateOpen {
			out = append(out, iid)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Apply implements Store.
func (m *Mem) Apply(_ context.Context, ch Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range ch.Opened { // as a store that has the occurrence says no, and nothing of the change is made
		if len(m.occ[o.IssueID]) >= o.Recurrence {
			return errors.New("alert: the occurrence is there already")
		}
	}
	for _, o := range ch.Opened {
		o.OpenedAt = micro(o.OpenedAt)
		is, ok := m.issues[o.IssueID]
		if !ok {
			is = &Issue{ID: o.IssueID, KG: o.KG, RootKind: o.RootKind, RootID: o.RootID, FirstOpened: o.OpenedAt}
			m.issues[o.IssueID] = is
		}
		is.State = StateOpen
		m.occ[o.IssueID] = append(m.occ[o.IssueID], o.Occurrence)
	}
	m.applyMembers(ch)
	m.applyEnds(ch)
	for _, d := range ch.Deliveries {
		if m.byKey[d.Key] {
			continue
		}
		m.byKey[d.Key] = true
		m.nextDel++
		d.ID, d.CreatedAt, d.NextAt = m.nextDel, micro(d.CreatedAt), micro(d.NextAt)
		m.deliveries = append(m.deliveries, &d)
	}
	if ch.SetCursor {
		m.cursor, m.cursorSet = ch.Cursor, true
	}
	return nil
}

func (m *Mem) applyMembers(ch Change) {
	for _, x := range ch.Add {
		if m.members[x.IssueID] == nil {
			m.members[x.IssueID] = map[[2]string]Member{}
		}
		m.members[x.IssueID][[2]string{x.Kind, x.ID}] = x
	}
	for _, x := range ch.Drop {
		delete(m.members[x.IssueID], [2]string{x.Kind, x.ID})
	}
}

func (m *Mem) applyEnds(ch Change) {
	for _, c := range ch.Checks {
		if list := m.occ[c.IssueID]; len(list) >= c.Recurrence && c.Recurrence > 0 {
			list[c.Recurrence-1].Check = c.Check
		}
	}
	for _, r := range ch.Resolved {
		if list := m.occ[r.IssueID]; len(list) >= r.Recurrence && r.Recurrence > 0 {
			at := micro(r.At)
			list[r.Recurrence-1].ResolvedAt = &at
			m.issues[r.IssueID].State = StateResolved
			delete(m.members, r.IssueID)
		}
	}
}

// Acknowledge implements Store.
func (m *Mem) Acknowledge(_ context.Context, id, by string, at time.Time) (Occurrence, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	is, ok := m.issues[id]
	if !ok || is.State != StateOpen {
		return Occurrence{}, false, ErrNotOpen
	}
	list := m.occ[id]
	cur := &list[len(list)-1]
	if cur.AckedAt != nil {
		return *cur, false, nil
	}
	t := micro(at)
	cur.AckedBy, cur.AckedAt = by, &t
	return *cur, true, nil
}

// Silence implements Store.
func (m *Mem) Silence(_ context.Context, s Silence) (Silence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s.From, s.Until = micro(s.From), micro(s.Until)
	for i := range m.silences {
		if p := &m.silences[i]; p.IssueID == s.IssueID && p.Active(s.From) {
			t := s.From
			p.EndedAt, p.EndedBy = &t, s.By
		}
	}
	m.nextSil++
	s.ID = m.nextSil
	m.silences = append(m.silences, s)
	return s, nil
}

// EndSilence implements Store.
func (m *Mem) EndSilence(_ context.Context, id, by string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ended := false
	for i := range m.silences {
		if p := &m.silences[i]; p.IssueID == id && p.Active(at) {
			t := micro(at)
			p.EndedAt, p.EndedBy = &t, by
			ended = true
		}
	}
	return ended, nil
}

// ActiveSilence implements Store.
func (m *Mem) ActiveSilence(_ context.Context, id string, at time.Time) (Silence, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.silences) - 1; i >= 0; i-- {
		if s := m.silences[i]; s.IssueID == id && s.Active(at) {
			return s, true, nil
		}
	}
	return Silence{}, false, nil
}

// Silences implements Store.
func (m *Mem) Silences(_ context.Context, id string) ([]Silence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Silence
	for _, s := range m.silences {
		if s.IssueID == id {
			out = append(out, s)
		}
	}
	return out, nil
}

// DueDeliveries implements Store.
func (m *Mem) DueDeliveries(_ context.Context, now time.Time, limit int) ([]Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Delivery
	for _, d := range m.deliveries {
		if (d.State == DeliveryPending || d.State == DeliveryFailed) && !d.NextAt.After(now) {
			out = append(out, *d)
			if len(out) == limit {
				break
			}
		}
	}
	return out, nil
}

// FinishDelivery implements Store.
func (m *Mem) FinishDelivery(_ context.Context, id int64, res Result) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.deliveries {
		if d.ID != id {
			continue
		}
		at := micro(res.At)
		d.State, d.Attempts, d.LastAt, d.LastError, d.NextAt = res.State, res.Attempts, &at, res.Error, micro(res.NextAt)
		if res.State == DeliverySent {
			d.SentAt = &at
		}
		return nil
	}
	return nil
}

// Deliveries implements Store.
func (m *Mem) Deliveries(_ context.Context, issue string) ([]Delivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Delivery
	for _, d := range m.deliveries {
		if issue == "" || d.IssueID == issue {
			out = append(out, *d)
		}
	}
	return out, nil
}

// RecordBeat implements Store.
func (m *Mem) RecordBeat(_ context.Context, route string, at time.Time, ok bool, errCode string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	b := m.beats[route]
	b.Route, b.LastAt = route, micro(at)
	if ok {
		t := micro(at)
		b.LastOKAt, b.LastError, b.Failures = &t, "", 0
	} else {
		b.LastError, b.Failures = errCode, b.Failures+1
	}
	m.beats[route] = b
	return nil
}

// Beats implements Store.
func (m *Mem) Beats(context.Context) ([]Beat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Beat, 0, len(m.beats))
	for _, b := range m.beats {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Route < out[j].Route })
	return out, nil
}
