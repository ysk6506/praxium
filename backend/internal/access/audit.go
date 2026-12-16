package access

import (
	"context"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The audit record (ADR-0194 8, 9): a table that is only added to. A line says who did what to which target and how it came out. It names ids
// and counts and never a value: no secret, no token, no row of the data.

// The outcomes of a line.
const (
	OutcomeAllowed = "allowed"
	OutcomeDenied  = "denied"
	OutcomeOK      = "ok"
	OutcomeRefused = "refused"
	OutcomeFailed  = "failed"
)

// The actions the product itself writes. A line of another action is a change of the definitions or of the sources that a route wrote by its own
// event name; the list is closed for what this unit's callers write.
const (
	ActionGrantCreated       = "grant_created"
	ActionGrantRevoked       = "grant_revoked"
	ActionSecretOpened       = "secret_opened"
	ActionQueryAudit         = "query_audit"
	ActionQuerySwitched      = "query_switched"
	ActionQueryRestored      = "query_restored"
	ActionMCPRead            = "mcp_read"
	ActionSecretSourcesHeld  = "secret_sources_held"
	ActionSecretSourcesFreed = "secret_sources_released"
	ActionSecretRotationDue  = "secret_rotation_due"
	ActionAuditPurged        = "audit_purged"
	// ActionHistoryPruned is the line of a round of the retention that deleted old history of a KG (ADR-0240); the system is its actor.
	ActionHistoryPruned = "history_pruned"
	// The actions on an alert (ADR-0216): an issue taken, held back for a time, and let go again.
	ActionAlertAcknowledged = "alert_acknowledged"
	ActionAlertSilenced     = "alert_silenced"
	ActionAlertSilenceEnded = "alert_silence_ended"
	ActionApproveProposal   = "definition_approved"
	// The actions on the definitions themselves (ADR-0247): a set that was made, whichever way (a change, a merged proposal, a revert, the command line),
	// and definitions that were handed out as a document. The detail names the items, their kinds and the fields that changed, never a value.
	ActionDefinitionChanged  = "definition_changed"
	ActionDefinitionExported = "definition_exported"
	ActionPrincipalCreated   = "principal_created"
	ActionPrincipalDisabled  = "principal_disabled"
	ActionTokenIssued        = "token_issued"
	ActionTokenRevoked       = "token_revoked"
	ActionBootstrap          = "bootstrap"
	ActionApprovalRefused    = "definition_approval_refused"
	// The actions on a rejection of a proposal (ADR-0225): the proposal sent back with a reason, and a rejection that was refused (who, why and for which items).
	ActionRejectProposal      = "definition_proposal_rejected"
	ActionRejectionRefused    = "definition_rejection_refused"
	ActionMaskedRead          = "read_masked"
	ActionSourceRunHeldDenied = "source_run_held"
	// ActionRESTRead is the line of a read of the KG over REST (find, get, neighbors): the same record as mcp_read, so that what the callers
	// read is one history (ADR-0201).
	ActionRESTRead = "rest_read"
	// ActionGraphQuery is the line of a Cypher query on the copy of a KG in FalkorDB (REST or MCP): the hash of the query, the number of rows and the
	// outcome, never the text of the query nor a value (ADR-0207).
	ActionGraphQuery = "graph_query"
)

// The kinds of target of a line of query_audit. A statement is a free-form one (by the hash of its text), a saved query is named by its id, and a built-in
// read is a statement the server made for a read of its own (find, get, neighbors, reach). The last is kept only for what the database refused: the lines of
// the reads themselves are rest_read and mcp_read, one for each call (ADR-0209).
const (
	TargetStatement   = "statement"
	TargetSavedQuery  = "saved_query"
	TargetBuiltinRead = "builtin_read"
)

// AuditEntry is one line. Seq and At are given by the log when they are zero.
type AuditEntry struct {
	Seq        int64
	At         time.Time
	Actor      string
	ActorKind  string
	Action     string
	TargetKind string
	TargetID   string
	KG         string
	Outcome    string
	TraceID    string
	Detail     map[string]any
}

// AuditQuery picks lines: a field that is set must be equal, Since is the first moment and Until the first moment that is out. The newest
// lines come first, at most Limit of them (a default when zero). A list (Actions, Actors, TargetKinds, TargetIDs, Outcomes) that is not empty picks the lines that
// have one of its values, and ActionPrefix the lines whose action begins with it (ADR-0225); every condition that is set must hold.
type AuditQuery struct {
	Action, Actor, TargetKind, TargetID, Outcome string
	Actions, Actors, TargetKinds, TargetIDs      []string
	Outcomes                                     []string
	ActionPrefix                                 string
	Since, Until                                 time.Time
	// BeforeSeq, when positive, picks only the lines with a number below it: the way to the next page of a long window (ADR-0201).
	BeforeSeq int64
	Limit     int
}

// DefaultAuditLimit and MaxAuditLimit bound a query of the log.
const (
	DefaultAuditLimit = 1000
	MaxAuditLimit     = 10000
)

// AuditLog is the port of the record. Append must not lose a line it said it kept.
type AuditLog interface {
	Append(ctx context.Context, e AuditEntry) error
	Query(ctx context.Context, q AuditQuery) ([]AuditEntry, error)
}

// AuditPurger is the port of the retention: it removes the lines older than a moment and says how many. It is the one way a line leaves.
type AuditPurger interface {
	Purge(ctx context.Context, before time.Time) (int64, error)
}

// secretKeys are names of detail that never go into a line, whatever a caller puts there.
var secretKeys = map[string]bool{
	"token": true, "secret": true, "password": true, "passwd": true, "authorization": true, "credential": true, "credentials": true,
	"value": true, "values": true, "plaintext": true, "private_key": true, "api_key": true, "fields": true, "hash": true, "bearer": true,
}

// tokenText finds the text of an access token (ADR-0044) or of a bearer credential in a string.
var tokenText = regexp.MustCompile(`(?i)pxm_[0-9a-f]{16}_[0-9a-f]{64}|bearer\s+[A-Za-z0-9._~+/=-]{8,}`)

// RemovedText stands where a secret was cut out.
const RemovedText = "[removed]"

// CleanDetail is the last defence of the record: it drops the keys that name a secret and cuts token-like text out of strings, at any depth. The
// callers put no value in the detail; this is for the one that does by mistake. The map it gets is not changed.
func CleanDetail(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if secretKeys[strings.ToLower(k)] {
			continue
		}
		out[k] = cleanValue(v)
	}
	return out
}

func cleanValue(v any) any {
	switch x := v.(type) {
	case string:
		return tokenText.ReplaceAllString(x, RemovedText)
	case map[string]any:
		return CleanDetail(x)
	case []string:
		out := make([]string, len(x))
		for i, s := range x {
			out[i] = tokenText.ReplaceAllString(s, RemovedText)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = cleanValue(e)
		}
		return out
	}
	return v
}

// MemoryAuditLog keeps the last lines in memory: for the tests and for a server that has no database (ADR-0194 8). It meets both ports.
type MemoryAuditLog struct {
	mu sync.Mutex
	// rows[start:] are the lines kept; the lines before start are dropped and are copied away only when they are as many as the kept ones, so that a
	// full log does not copy itself at every line.
	rows  []AuditEntry
	start int
	max   int
	seq   int64
	clock func() time.Time
}

var (
	_ AuditLog    = (*MemoryAuditLog)(nil)
	_ AuditPurger = (*MemoryAuditLog)(nil)
)

// NewMemoryAuditLog keeps at most max lines (100000 when max is not positive). clock stamps the lines that come without a time.
func NewMemoryAuditLog(max int, clock func() time.Time) *MemoryAuditLog {
	if max <= 0 {
		max = 100000
	}
	if clock == nil {
		clock = kernel.SystemClock{}.Now
	}
	return &MemoryAuditLog{max: max, clock: clock}
}

// Append keeps a line, dropping the oldest when the log is full.
func (m *MemoryAuditLog) Append(_ context.Context, e AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.seq++
	e.Seq = m.seq
	if e.At.IsZero() {
		e.At = m.clock()
	}
	e.Detail = CleanDetail(e.Detail)
	m.rows = append(m.rows, e)
	if len(m.rows)-m.start > m.max {
		m.rows[m.start] = AuditEntry{}
		m.start++
		if m.start >= m.max {
			m.rows, m.start = append([]AuditEntry(nil), m.rows[m.start:]...), 0
		}
	}
	return nil
}

// Query gives the lines the query picks, the newest first.
func (m *MemoryAuditLog) Query(_ context.Context, q AuditQuery) ([]AuditEntry, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = DefaultAuditLimit
	}
	limit = min(limit, MaxAuditLimit)
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AuditEntry
	for i := len(m.rows) - 1; i >= m.start && len(out) < limit; i-- {
		if AuditMatches(m.rows[i], q) {
			out = append(out, m.rows[i])
		}
	}
	return out, nil
}

// Purge removes the lines older than a moment.
func (m *MemoryAuditLog) Purge(_ context.Context, before time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var keep []AuditEntry
	live := m.rows[m.start:]
	for _, r := range live {
		if !r.At.Before(before) {
			keep = append(keep, r)
		}
	}
	n := int64(len(live) - len(keep))
	m.rows, m.start = keep, 0
	return n, nil
}

// AuditMatches says whether a line is one the query picks.
func AuditMatches(e AuditEntry, q AuditQuery) bool {
	return auditFieldsMatch(e, q) && auditWhenMatches(e, q)
}

// pickedBy says whether a value is the one a query names, or one of the list it names; a query that names none picks any.
func pickedBy(one string, many []string, got string) bool {
	return (one == "" || got == one) && (len(many) == 0 || slices.Contains(many, got))
}

func auditFieldsMatch(e AuditEntry, q AuditQuery) bool {
	return pickedBy(q.Action, q.Actions, e.Action) && pickedBy(q.Actor, q.Actors, e.Actor) &&
		pickedBy(q.TargetKind, q.TargetKinds, e.TargetKind) && pickedBy(q.TargetID, q.TargetIDs, e.TargetID) &&
		pickedBy(q.Outcome, q.Outcomes, e.Outcome) && strings.HasPrefix(e.Action, q.ActionPrefix)
}

func auditWhenMatches(e AuditEntry, q AuditQuery) bool {
	return (q.Since.IsZero() || !e.At.Before(q.Since)) && (q.Until.IsZero() || e.At.Before(q.Until)) && (q.BeforeSeq <= 0 || e.Seq < q.BeforeSeq)
}

// SortNewestFirst orders lines by their number, the newest first.
func SortNewestFirst(rows []AuditEntry) {
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Seq > rows[j].Seq })
}
