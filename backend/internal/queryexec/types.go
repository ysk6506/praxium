package queryexec

import (
	"time"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// Path is the way a query reaches the executor (query-execution.md 1): the three paths of reading.
type Path string

// The paths. Only a person may use PathAdHoc, and only through REST.
const (
	PathBuiltin Path = "builtin" // the SQL is made by the server
	PathSaved   Path = "saved"   // SQL that a person wrote and saved as a definition
	PathAdHoc   Path = "adhoc"   // SQL a person writes for each call
)

// Channel is the interface the answer goes to, which sets the limits of the answer.
type Channel string

// The channels.
const (
	ChannelREST Channel = "rest"
	ChannelMCP  Channel = "mcp"
)

// The limits of the answer and of the time (query-execution.md 5). They are the starting values and a Config may change them.
const (
	MCPMaxRows         = 200
	RESTMaxRows        = 10000
	MCPMaxBytes        = 32 << 10 // about 8000 tokens
	RESTMaxBytes       = 16 << 20
	MaxRowBytes        = 1 << 20
	MaxSQLBytes        = 64 << 10
	AdHocTimeout       = 10 * time.Second
	AdHocTimeoutMax    = 30 * time.Second
	RESTTimeout        = 30 * time.Second
	MCPTimeout         = 10 * time.Second
	TransactionTimeout = 60 * time.Second
	TempFileBytes      = 2 << 30
	// DefaultPerAccount is how many queries of the same pool one account may run at once.
	DefaultPerAccount = 2
	// DefaultPinnedReads is how many reads pinned to an older change number run at once.
	DefaultPinnedReads = 2
)

// Reason is why a call did not give rows. It is stable: a caller sorts the answer by it.
type Reason string

// The reasons.
const (
	ReasonRejected   Reason = "rejected"           // the screen refused the text
	ReasonForbidden  Reason = "forbidden"          // the caller may not use this path
	ReasonKilled     Reason = "killed"             // an operator turned the query off
	ReasonBusy       Reason = "busy"               // no place in the pool, or the account has its share
	ReasonTimeout    Reason = "timeout"            // a time limit passed
	ReasonDenied     Reason = "denied"             // the database refused a right: a function, a schema, a write
	ReasonResource   Reason = "resource"           // the disk or the memory limit of the database
	ReasonBudget     Reason = "budget"             // a graph function spent its budget of nodes
	ReasonRowTooBig  Reason = "row_too_big"        // a row is bigger than the limit of a row
	ReasonNotFound   Reason = "not_found"          // the KG is not there, or is closed
	ReasonNotReady   Reason = "not_ready"          // the change number cannot be read (not reached yet)
	ReasonGone       Reason = "history_gone"       // the change number is under what the history still holds
	ReasonGeneration Reason = "generation_changed" // the KG is in another generation than the call expected (a restore came between)
	ReasonDatabase   Reason = "database"           // the database answered with an error of the query
	ReasonCancelled  Reason = "cancelled"          // the caller went away
	ReasonUnhardened Reason = "unhardened"         // the functions that can do harm still run for everyone (Harden)
	ReasonInternal   Reason = "internal"
)

var reasonMessages = map[Reason]string{
	ReasonRejected:   "the query is refused",
	ReasonForbidden:  "this caller may not run this kind of query",
	ReasonKilled:     "this query is turned off",
	ReasonBusy:       "the server is busy with other queries; try again",
	ReasonTimeout:    "the query took longer than its time limit",
	ReasonDenied:     "the database does not allow the query",
	ReasonResource:   "the query used more of the disk or the memory than it may",
	ReasonBudget:     "the graph function visited more nodes than its budget",
	ReasonRowTooBig:  "a row of the answer is bigger than the limit of a row",
	ReasonNotFound:   "the KG is not there",
	ReasonNotReady:   "that change number cannot be read",
	ReasonGone:       "the KG no longer holds that change number",
	ReasonGeneration: "the KG is in another generation than the call expected",
	ReasonDatabase:   "the database refused the query",
	ReasonCancelled:  "the call was cancelled",
	ReasonUnhardened: "the database is not prepared for free-form queries (the functions that can do harm still run for everyone)",
	ReasonInternal:   "the executor failed",
}

// Error is the one error of the executor. Message is fixed text of the executor's own; Value is what the database said, cleaned and cut, which may
// hold values of the data and so is shown as a value and never as text of the product (kg-mcp.md 4.3).
type Error struct {
	Reason   Reason
	SQLState string
	Message  string
	Value    string
	// RetryAfter is, for a busy answer, when it is worth trying again.
	RetryAfter time.Duration
	// Floor and FloorAt are, for ReasonGone, the oldest change number that can be read and when it was applied (the zero time when it is not known).
	Floor   int64
	FloorAt time.Time
	cause   error
}

func (e *Error) Error() string {
	s := string(e.Reason) + ": " + e.Message
	if e.SQLState != "" {
		s += " (" + e.SQLState + ")"
	}
	return s
}

// Unwrap is the error of the driver or the context that caused this one.
func (e *Error) Unwrap() error { return e.cause }

func newError(r Reason, cause error) *Error {
	return &Error{Reason: r, Message: reasonMessages[r], cause: cause}
}

// Mode is what a call asks of the query: its rows (the default), the columns it would give, or the plan the database would run.
type Mode string

// The modes. Describe and Explain run nothing: the first prepares the query with a limit of no rows, the second asks for the plan without
// running it (EXPLAIN with no ANALYZE). Both go through the same checks, the same transaction and the same role as a run.
const (
	ModeRun      Mode = ""
	ModeDescribe Mode = "describe"
	ModeExplain  Mode = "explain"
)

// Request is one call.
type Request struct {
	// Mode is what is asked; the default runs the query.
	Mode    Mode
	Caller  Caller
	Path    Path
	Channel Channel
	KGNo    int64
	Grade   model.Sensitivity
	// Scope is the row scope of a caller whose grants cut the objects it reads by conditions on scope keys (ADR-0204): the call runs in the scoped set of the
	// query schema, whose views show the rows the scope covers and nothing else. Nil is a caller who reads every row of the grade; it reads the usual set.
	Scope *model.RowScope
	SQL   string
	Args  []any
	// ReadAt reads the KG as of this change number and not as of the head (ADR-0198): zero reads the head. A change number above what can be read
	// or under what the history keeps is refused (ReasonNotReady). A pinned read is costly, so only PinnedReads of them run at a time and each has
	// half the time of the channel.
	ReadAt int64
	// Generation is the generation of the KG the caller expects (zero: any); another one is refused (ReasonGeneration, REQ-237).
	Generation int64
	// SavedID is the id of the saved query, for its switch and the audit.
	SavedID string
	// MaxRows asks for fewer rows than the channel gives; Timeout asks for a shorter time (or, for a free-form query, a longer one up to its largest).
	MaxRows int
	Timeout time.Duration
	// WorkMemMB and ParallelWorkers are the settings of the plan that a saved query carries (REQ-624, ADR-0195): the memory of one sort or hash of the query and
	// the workers one node of it may start. They are numbers inside the bounds below, never text, so the executor writes them into its own statement; 0 keeps the
	// executor's value (DefaultWorkMemMB, no parallel workers).
	WorkMemMB       int
	ParallelWorkers int
}

// The settings of the plan and their bounds: a saved query may ask for more memory or for workers, inside these.
const (
	DefaultWorkMemMB   = 16
	MaxWorkMemMB       = 64
	MaxParallelWorkers = 4
)

// Caller is who asks. Account is the id the audit and the share of the pool are kept by; a free-form query needs a person (Human) who has the
// ability (AdHoc): the token of a service account never does, whatever role it has (query-execution.md 1).
type Caller struct {
	Account string
	Human   bool
	AdHoc   bool
}

// Result is what a query gave. Truncated says that the answer was cut at a limit and Hint how to narrow the query.
type Result struct {
	Columns []string
	// Types are the names of the types of the columns by the database (text, int8, timestamptz ...); the same length as Columns.
	Types     []string
	Rows      [][]any
	Truncated bool
	Hint      string
	// Generation and ChangeSeq are what the KG was when the query ran: the head row was read by the first statement of the same transaction. Watermark says
	// that the set of the query schema for a large apply was the one read, and ChangeSeq is then the change number the KG can be read to.
	Generation int64
	ChangeSeq  int64
	Watermark  bool
	// Pinned says that the rows are as of the change number the call named (ChangeSeq), whatever the head was.
	Pinned  bool
	Elapsed time.Duration
}
