package alert

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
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
