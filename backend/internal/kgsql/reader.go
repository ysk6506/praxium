package kgsql

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// Target is the KG a question names, as the executor addresses it.
type Target struct {
	// No is the number of the KG, which names its schemas; ID is its id, which the answers say.
	No int64
	ID string
	// Production says the KG is the production KG, which answers to the alias main (ADR-0253: an answer tells a KG by its id and by its alias).
	Production bool
}

// Config is what a reader is made of.
type Config struct {
	// Exec runs the statements.
	Exec *queryexec.Executor
	// Registry is the model the reader first reads by; With gives a reader of another one.
	Registry *model.Registry
	// Resolve finds the KG a name, an id or the alias main stands for; a KG that is not there is an error of graph.CodeKGNotFound.
	Resolve func(ctx context.Context, ref string) (Target, error)
	// Clock ages the values for max_staleness.
	Clock kernel.Clock
	// Observer tells when each source was last read in full, which the freshness of a value is told from (ADR-0199); nil leaves the values as fresh as the time
	// their source wrote them.
	Observer query.Observer
	// MaxWait is the longest a question may wait for a change number (min_seq with wait_timeout); a longer wait_timeout is cut to it. Zero is
	// query.MaxWaitTimeout.
	MaxWait time.Duration
	// TotalCap is how many matches a list counts exactly (the server setting total_cap); a list with more says the cap and total_relation "gte". Zero is
	// query.DefaultTotalCap (ADR-0241).
	TotalCap int
}

// totalCap is the number a count stops at.
func (r *Reader) totalCap() int {
	if r.cfg.TotalCap > 0 {
		return r.cfg.TotalCap
	}
	return query.DefaultTotalCap
}

// Reader implements kgread.Reader over the query executor.
type Reader struct {
	cfg Config
	reg *model.Registry
	ix  *index
}

var (
	_ kgread.Reader    = (*Reader)(nil)
	_ kgread.ReaderFor = (*Reader)(nil)
)

// New makes a reader.
func New(cfg Config) (*Reader, error) {
	if cfg.Exec == nil || cfg.Registry == nil || cfg.Resolve == nil || cfg.Clock == nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "a reader needs an executor, a registry, a way to find a KG and a clock")
	}
	return &Reader{cfg: cfg, reg: cfg.Registry, ix: newIndex(cfg.Registry)}, nil
}

// With is the reader of another model: the same executor and clock, with the types and links of reg (ADR-0152).
func (r *Reader) With(reg *model.Registry) kgread.Reader {
	if reg == nil || reg == r.reg {
		return r
	}
	return &Reader{cfg: r.cfg, reg: reg, ix: newIndex(reg)}
}

// WithObserver is the reader with an observer of the runs of the sources.
func (r *Reader) WithObserver(o query.Observer) *Reader {
	c := *r
	c.cfg.Observer = o
	return &c
}

// frame is one question being answered: who asks, the KG, and the point it is read at.
type frame struct {
	who    kgread.Who
	target Target
	c      query.Common
	// readAt is the change number the question pins, or zero for the head.
	readAt int64
	// version is the sealed version the question pinned by, or empty.
	version string
	// observed is when each source was last read in full; nil when it is not known or the question reads a past point (ADR-0199).
	observed map[string]time.Time
	// cur is the cursor of a later page.
	cur *query.Cursor
}

// begin takes the common input: the defaults and their limits, the KG, the point it is read at (a version is turned into its change number),
// and, when the question asks to wait for a change number, the wait.
func (r *Reader) begin(ctx context.Context, who kgread.Who, c query.Common) (*frame, error) {
	c, err := normalize(c)
	if err != nil {
		return nil, err
	}
	t, err := r.cfg.Resolve(ctx, c.KG)
	if err != nil {
		return nil, refusal(err, &frame{c: c})
	}
	f := &frame{who: who, target: t, c: c}
	if err := r.pin(ctx, f); err != nil {
		return nil, err
	}
	return f, nil
}

// normalize gives the common input its defaults and refuses a limit, a view, a shape or a pair of points that is not one.
func normalize(c query.Common) (query.Common, error) {
	if c.Limit == 0 {
		c.Limit = query.DefaultLimit
	}
	if c.Limit < 1 || c.Limit > query.MaxLimit {
		return c, kernel.Errorf(query.CodeLimitInvalid, "limit %d is outside 1 to %d", c.Limit, query.MaxLimit)
	}
	switch c.View {
	case "":
		c.View = query.ViewAsObserved
	case query.ViewAsObserved, query.ViewAsDesigned:
	default:
		return c, query.InputError("view", "view %q is not as_designed or as_observed", c.View)
	}
	switch c.Shape {
	case "":
		c.Shape = query.ShapeSummary
	case query.ShapeSummary, query.ShapeItems:
	default:
		return c, query.InputError("shape", "shape %q is not summary or items", c.Shape)
	}
	if c.KGVersionID != "" && c.ChangeSeq != nil {
		return c, query.InputError("kg_version_id", "give kg_version_id or change_seq, not both")
	}
	return c, nil
}

// pin sets the point the question is read at: the change number of the sealed version, the change number it names, or, when it asks to wait for one, the
// head once it has reached it.
func (r *Reader) pin(ctx context.Context, f *frame) error {
	c := f.c
	switch {
	case c.KGVersionID != "":
		if _, err := kernel.ParseID[graph.VersionKind](c.KGVersionID); err != nil {
			return query.InputError("kg_version_id", "kg_version_id %q is not a version id", c.KGVersionID)
		}
		res, err := r.run(ctx, f, "SELECT change_seq FROM kg_version WHERE version_id = $1", []any{c.KGVersionID}, 1)
		if err != nil {
			return err
		}
		if len(res.Rows) == 0 {
			return query.VersionMissing(c.KGVersionID)
		}
		f.readAt, f.version = whole(res.Rows[0][0]), c.KGVersionID
	case c.ChangeSeq != nil:
		if *c.ChangeSeq < 1 {
			return kernel.Errorf(graph.CodeNotReadable, "change number %d is not readable: the KG has nothing before its first change", *c.ChangeSeq)
		}
		f.readAt = *c.ChangeSeq
	case c.MinSeq > 0:
		return r.wait(ctx, f, c.MinSeq, c.WaitTimeout)
	}
	return nil
}

// waitPoll is how long a wait for a change number lets pass between two looks at the head of the KG.
const waitPoll = 100 * time.Millisecond

// wait holds the question until the KG can be read through the change number, or the time is up. The time is cut at the longest wait the server allows
// (query.MaxWaitTimeout, or Config.MaxWait). The looks are not reads of the caller: they go round the executor (queryexec.Readable), so they write no line of
// the audit and take no share of the account; a context that ends stops the wait at once.
func (r *Reader) wait(ctx context.Context, f *frame, minSeq int64, limit time.Duration) error {
	limit = min(max(limit, 0), r.maxWait())
	end, err := r.cfg.Exec.BeginWait()
	if err != nil {
		return refusal(err, f)
	}
	defer end()
	deadline := r.cfg.Clock.Now().Add(limit)
	for {
		gen, through, err := r.cfg.Exec.Readable(ctx, f.target.No)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return cerr
			}
			return refusal(err, f)
		}
		if f.c.Generation != 0 && f.c.Generation != gen {
			return kernel.Errorf(graph.CodeGenerationChanged, "the KG is not in generation %d any more", f.c.Generation)
		}
		if through >= minSeq {
			return nil
		}
		if !r.cfg.Clock.Now().Before(deadline) {
			return kernel.Errorf(graph.CodeWaitTimeout, "the change number %d was not readable in time: the KG is readable through %d", minSeq, through)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(waitPoll):
		}
	}
}

// maxWait is the longest a question waits for a change number.
func (r *Reader) maxWait() time.Duration {
	if r.cfg.MaxWait > 0 {
		return r.cfg.MaxWait
	}
	return query.MaxWaitTimeout
}

// run sends one statement of the question. A statement that follows the first of a question reads as the pin of the question says: they are
// of one question and the head may have moved, so a question of several statements takes its point from the first (see Neighbors).
func (r *Reader) run(ctx context.Context, f *frame, sql string, args []any, maxRows int) (*queryexec.Result, error) {
	return r.runOn(ctx, f, sql, args, false)
}

// runOn is run on the channel of an agent when agent says so: 200 rows and 10 seconds. The reads that page their answers ask for as many rows as the page and
// the counts have, so they run on the channel of the REST routes; the size of the answer to an agent is the business of the tools (ADR-0190).
func (r *Reader) runOn(ctx context.Context, f *frame, sql string, args []any, agent bool) (*queryexec.Result, error) {
	maxRows := 0
	req := queryexec.Request{
		Caller: queryexec.Caller{Account: f.who.Account}, Path: queryexec.PathBuiltin, Channel: queryexec.ChannelREST, KGNo: f.target.No, Grade: f.who.Grade, Scope: f.who.Scope,
		SQL: sql, Args: args, MaxRows: maxRows, ReadAt: f.readAt, Generation: f.c.Generation,
	}
	if agent {
		req.Channel = queryexec.ChannelMCP
	}
	res, err := r.cfg.Exec.Run(ctx, req)
	if err != nil {
		return nil, refusal(err, f)
	}
	return res, nil
}

// refusal turns what the executor refused into the error the use case maps to a problem: the stable codes of the storage for the point and the
// generation, and for the rest the refusal of a query, which says the reason.
func refusal(err error, f *frame) error {
	var xe *queryexec.Error
	if !errors.As(err, &xe) {
		return err
	}
	switch xe.Reason {
	case queryexec.ReasonGeneration:
		return kernel.Errorf(graph.CodeGenerationChanged, "the KG is not in generation %d any more", f.c.Generation)
	case queryexec.ReasonNotReady:
		return kernel.Errorf(graph.CodeNotReadable, "change number %d is not readable yet", f.readAt)
	case queryexec.ReasonGone:
		asked := strconv.FormatInt(f.readAt, 10)
		if f.version != "" {
			asked = f.version
		}
		return graph.NewHistoryGone(asked, xe.Floor, xe.FloorAt)
	case queryexec.ReasonNotFound:
		return kernel.Errorf(graph.CodeKGNotFound, "no KG %q", f.c.KG)
	}
	return &kgread.QueryRefused{Reason: string(xe.Reason), Message: xe.Message, SQLState: xe.SQLState, Value: xe.Value, RetryAfter: xe.RetryAfter, Floor: xe.Floor, FloorAt: xe.FloorAt}
}

// envelope is the part of an answer every question shares. A built-in read says where it was read (the KG, its generation and the change number) and
// whether the question pinned the point; it has no count of hidden objects (REQ-590).
func (r *Reader) envelope(f *frame, res *queryexec.Result, rc query.ResultComplete, use *query.Usage) query.Envelope {
	as := query.AsOf{KGID: f.target.ID, Generation: int(res.Generation), ChangeSeq: res.ChangeSeq, Pinned: res.Pinned}
	if f.target.Production {
		alias := graph.MainAlias
		as.KGAlias = &alias
	}
	if f.version != "" {
		v := f.version
		as.SealedVersion = &v
	}
	vol := "current"
	if res.Pinned {
		vol = "omitted"
	}
	return query.Envelope{AsOf: as, VolatileAsOf: vol, ServedBy: query.ServedBy{Role: "api_sql"}, Freshness: use.Freshness(), Evidence: use.Evidence(),
		ResultComplete: rc, ModelLimits: []string{}, Warnings: []string{}}
}

func whole(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int32:
		return int64(x)
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}

func text(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return ""
	}
	return ""
}

// quote writes a name as an identifier of SQL.
func quote(name string) string { return pgschema.QuoteIdent(name) }

// designedBasis is the condition that a basis (a column or an expression) is one the view as_designed counts.
func designedBasis(expr string) string { return expr + " IN ('configured', 'declared')" }

func lowerContains(s, sub string) bool { return strings.Contains(strings.ToLower(s), sub) }
