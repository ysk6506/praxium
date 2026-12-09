package queryexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

// Outcome is how a call ended, as the audit records it.
type Outcome string

// The outcomes. A refusal of any kind is its own outcome, so the audit shows what was tried as well as what ran.
const (
	OutcomeOK        Outcome = "ok"
	OutcomeRefused   Outcome = "refused"   // the screen or the check of the caller said no
	OutcomeKilled    Outcome = "killed"    // an operator had turned the query off
	OutcomeBusy      Outcome = "busy"      // no place in the pool
	OutcomeTimeout   Outcome = "timeout"   // a time limit passed
	OutcomeDenied    Outcome = "denied"    // the database refused a right
	OutcomeLimit     Outcome = "limit"     // a limit of the database or of the graph functions (disk, memory, the budget)
	OutcomeError     Outcome = "error"     // another failure
	OutcomeCancelled Outcome = "cancelled" // the caller went away
)

// Event is one line of the audit: who, by which path, which statement (its hash, never its text, which may hold values), how many rows,
// how long (REQ-586).
type Event struct {
	At      time.Time
	Account string
	Path    Path
	Channel Channel
	KGNo    int64
	Grade   string
	SQLHash string
	SavedID string
	// Mode is what was asked: the rows (empty), the columns (describe) or the plan (explain).
	Mode     Mode
	Rows     int
	Elapsed  time.Duration
	Outcome  Outcome
	Reason   Reason
	SQLState string
	// Truncated says the answer was cut at a limit.
	Truncated bool
}

// Auditor takes the audit lines. Record must not fail the call: a sink that cannot keep a line reports that itself.
type Auditor interface {
	Record(ctx context.Context, e Event)
}

// MemoryAudit keeps the last lines in memory: for tests, and for a server that has no sink yet.
type MemoryAudit struct {
	mu     sync.Mutex
	events []Event
	max    int
}

// NewMemoryAudit keeps at most max lines (1000 when max is not positive).
func NewMemoryAudit(max int) *MemoryAudit {
	if max <= 0 {
		max = 1000
	}
	return &MemoryAudit{max: max}
}

// Record keeps a line, dropping the oldest when it is full.
func (m *MemoryAudit) Record(_ context.Context, e Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
	if len(m.events) > m.max {
		m.events = append([]Event(nil), m.events[len(m.events)-m.max:]...)
	}
}

// Events is a copy of the lines kept, the oldest first.
func (m *MemoryAudit) Events() []Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Event(nil), m.events...)
}

// HashSQL is the hash of a statement that the audit and the switches name it by: the SHA-256 of its text without the space around it.
func HashSQL(sql string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sql)))
	return hex.EncodeToString(sum[:])
}

// Switches are the queries an operator turned off: a saved query by its id, a free-form query by the hash of its statement. The
// executor refuses a query that is off, and the refusal is in the audit (REQ-586). The list is kept in the memory of the server.
type Switches struct {
	mu     sync.RWMutex
	saved  map[string]bool
	hashes map[string]bool
}

// NewSwitches makes an empty list.
func NewSwitches() *Switches {
	return &Switches{saved: map[string]bool{}, hashes: map[string]bool{}}
}

// KillSaved turns a saved query off by its id; Restore turns it on again.
func (s *Switches) KillSaved(id string) { s.set(s.saved, id, true) }

// KillHash turns the statement with that hash off.
func (s *Switches) KillHash(hash string) { s.set(s.hashes, strings.ToLower(hash), true) }

// RestoreSaved and RestoreHash turn a query on again.
func (s *Switches) RestoreSaved(id string) { s.set(s.saved, id, false) }

// RestoreHash turns the statement with that hash on again.
func (s *Switches) RestoreHash(hash string) { s.set(s.hashes, strings.ToLower(hash), false) }

func (s *Switches) set(m map[string]bool, key string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if on {
		m[key] = true
	} else {
		delete(m, key)
	}
}

// Killed says whether a saved query or a statement is off.
func (s *Switches) Killed(savedID, hash string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return (savedID != "" && s.saved[savedID]) || s.hashes[hash]
}
