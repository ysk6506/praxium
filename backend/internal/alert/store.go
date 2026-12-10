package alert

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"
)

// IssueID is the id of the issue of a root cause. It follows from the KG and the root cause alone, so that the same root cause is the same issue
// whenever it comes up, on any server, and no table has to be read to know it (REQ-548).
func IssueID(kg, kind, id string) string {
	sum := sha256.Sum256([]byte("praxium-issue/1\x00" + kg + "\x00" + kind + "\x00" + id))
	return "iss_" + hex.EncodeToString(sum[:8])
}

// The states of an issue.
const (
	StateOpen     = "open"
	StateResolved = "resolved"
)

// Occurrence is one time an issue came up: the recurrence number, when it began and ended, and what matched it.
type Occurrence struct {
	IssueID    string     `json:"issue_id"`
	Recurrence int        `json:"recurrence"`
	OpenedAt   time.Time  `json:"opened_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	Severity   string     `json:"severity"`
	RuleID     string     `json:"rule_id"`
	Route      string     `json:"route"`
	// Check is the check of the root cause that says what is wrong (a name of the closed list of the health).
	Check   string     `json:"check"`
	AckedBy string     `json:"acknowledged_by,omitempty"`
	AckedAt *time.Time `json:"acknowledged_at,omitempty"`
}

// Issue is an issue with the occurrence that is its latest.
type Issue struct {
	ID       string `json:"issue_id"`
	KG       string `json:"kg"`
	RootKind string `json:"root_kind"`
	RootID   string `json:"root_id"`
	State    string `json:"state"`
	// FirstOpened is when the first occurrence began.
	FirstOpened time.Time `json:"first_opened_at"`
	Occurrence
}

// Member is a resource that belongs to an open issue: the root cause itself and what depends on it that is not good.
type Member struct {
	IssueID string `json:"issue_id"`
	Kind    string `json:"resource_kind"`
	ID      string `json:"resource_id"`
	State   string `json:"health_state"`
}

// Silence holds an issue back from the hand-over for a time. It does not end the issue: the issue goes on, and the events of the stream still tell it.
type Silence struct {
	ID      int64      `json:"silence_id"`
	IssueID string     `json:"issue_id"`
	From    time.Time  `json:"from"`
	Until   time.Time  `json:"until"`
	Reason  string     `json:"reason,omitempty"`
	By      string     `json:"by"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
	EndedBy string     `json:"ended_by,omitempty"`
}

// Active says whether the silence holds at the moment.
func (s Silence) Active(at time.Time) bool {
	return s.EndedAt == nil && !at.Before(s.From) && at.Before(s.Until)
}

// The events of a delivery and its states.
const (
	EventOpened    = "issue_opened"
	EventRecurred  = "issue_recurred"
	EventResolved  = "issue_resolved"
	EventHeartbeat = "heartbeat"

	DeliveryPending  = "pending"
	DeliverySent     = "sent"
	DeliveryFailed   = "failed"
	DeliveryDead     = "dead"
	DeliverySilenced = "silenced"
)

// Delivery is one thing to be handed over to a route: the body that goes out, and where the hand-over stands. Key is the key the same alert is never
// handed over twice by, and the receiver gets it as the Idempotency-Key.
type Delivery struct {
	ID         int64      `json:"delivery_id"`
	Key        string     `json:"key"`
	KG         string     `json:"kg"`
	IssueID    string     `json:"issue_id"`
	Recurrence int        `json:"recurrence"`
	Event      string     `json:"event"`
	Route      string     `json:"route"`
	State      string     `json:"state"`
	Attempts   int        `json:"attempts"`
	NextAt     time.Time  `json:"next_attempt_at"`
	LastAt     *time.Time `json:"last_attempt_at,omitempty"`
	LastError  string     `json:"last_error,omitempty"`
	SentAt     *time.Time `json:"sent_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	Body       []byte     `json:"-"`
}

// DeliveryKey is the key of a delivery: the alert, what happened to it and where it goes.
func DeliveryKey(issue string, recurrence int, event, route string) string {
	return issue + "#" + strconv.Itoa(recurrence) + "#" + event + "#" + route
}

// Beat is where the heartbeat to a route stands.
type Beat struct {
	Route     string     `json:"route"`
	LastAt    time.Time  `json:"last_beat_at"`
	LastOKAt  *time.Time `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	// Failures is how many beats in a row failed.
	Failures int `json:"failures"`
}

// Opening begins an occurrence; the issue is made when it is not there.
type Opening struct {
	KG       string
	RootKind string
	RootID   string
	Occurrence
}

// Resolution ends the occurrence of an issue.
type Resolution struct {
	IssueID    string
	Recurrence int
	At         time.Time
}

// CheckUpdate says the check of the root cause of an open occurrence changed.
type CheckUpdate struct {
	IssueID    string
	Recurrence int
	Check      string
}

// Change is what one transition makes, and the cursor it moves to. A store applies it all or none of it (REQ-1240): so a transition is never counted
// twice and never lost.
type Change struct {
	// Cursor is the number of the transition that is done, and is kept when SetCursor says so (the cursor may be zero: the alerts began and there was no
	// transition to do).
	Cursor     int64
	SetCursor  bool
	Opened     []Opening
	Add        []Member
	Drop       []Member
	Checks     []CheckUpdate
	Resolved   []Resolution
	Deliveries []Delivery
}

// IssueQuery picks issues. Empty fields match everything.
type IssueQuery struct {
	KG    string
	State string
}

// Result is how an attempt to hand something over came out.
type Result struct {
	State    string
	Attempts int
	At       time.Time
	NextAt   time.Time
	Error    string
}

// ErrNotOpen is the answer to the acknowledgement of an issue that is not open.
var ErrNotOpen = errors.New("alert: the issue is not open")

// Store keeps the state of the alerts. The memory store of this unit and the PostgreSQL adapter (adapter.pgalert) implement it and the same tests run on
// both.
type Store interface {
	// Cursor is the number of the last transition that was done, and false when none was (the alerts never ran).
	Cursor(ctx context.Context) (int64, bool, error)
	Issue(ctx context.Context, id string) (Issue, bool, error)
	Issues(ctx context.Context, q IssueQuery) ([]Issue, error)
	Occurrences(ctx context.Context, id string) ([]Occurrence, error)
	Members(ctx context.Context, id string) ([]Member, error)
	// IssuesOfMember gives the ids of the open issues the resource belongs to.
	IssuesOfMember(ctx context.Context, kg, kind, id string) ([]string, error)
	// Apply makes the change, all of it or none. A delivery with a key that is there is not made again.
	Apply(ctx context.Context, ch Change) error
	// Acknowledge marks the open occurrence of the issue as taken by the subject. It says whether it changed anything: one that was taken is left as it
	// was. An issue that is not open is ErrNotOpen.
	Acknowledge(ctx context.Context, id, by string, at time.Time) (Occurrence, bool, error)
	// Silence holds the issue back; the silence that held it before ends.
	Silence(ctx context.Context, s Silence) (Silence, error)
	// EndSilence ends the silence that holds the issue, and says whether one did.
	EndSilence(ctx context.Context, id, by string, at time.Time) (bool, error)
	// ActiveSilence gives the silence that holds the issue at the moment.
	ActiveSilence(ctx context.Context, id string, at time.Time) (Silence, bool, error)
	Silences(ctx context.Context, id string) ([]Silence, error)
	// DueDeliveries gives the deliveries to try now (pending, or failed and due), oldest first.
	DueDeliveries(ctx context.Context, now time.Time, limit int) ([]Delivery, error)
	FinishDelivery(ctx context.Context, id int64, res Result) error
	Deliveries(ctx context.Context, issue string) ([]Delivery, error)
	RecordBeat(ctx context.Context, route string, at time.Time, ok bool, errCode string) error
	Beats(ctx context.Context) ([]Beat, error)
}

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
	for _, x := range ch.Add {
		if m.members[x.IssueID] == nil {
			m.members[x.IssueID] = map[[2]string]Member{}
		}
		m.members[x.IssueID][[2]string{x.Kind, x.ID}] = x
	}
	for _, x := range ch.Drop {
		delete(m.members[x.IssueID], [2]string{x.Kind, x.ID})
	}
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
