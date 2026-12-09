package ingest

import (
	"math/big"
	"regexp"
	"strings"
	"time"
)

// Incremental reading (REQ-124, ADR-0189). A dataset whose receive_mode is incremental reads only what changed since the last run: the
// source is asked for the rows whose cursor column is past the cursor the last run left, and the run keeps the biggest value it saw as the
// next cursor. What such a read shows is true, but a row it does not show may still be there, so it is read as what was seen
// (CoverageSeenOnly) and never closes a record. Now and then the whole dataset is read (full_every, or a person asks), and that read is
// the one that finds what is gone.

// The receive modes of a dataset.
const (
	ReceiveSnapshot    = "snapshot"
	ReceiveIncremental = "incremental"
)

// The kinds of a cursor, and the places an http dataset carries it in.
const (
	CursorTime    = "time"
	CursorNumber  = "number"
	CursorInQuery = "query"
	CursorInBody  = "body"
)

// The least and the most full_every may be, and its default: the whole dataset is read again when the last whole read is older.
const (
	MinFullEvery     = time.Minute
	MaxFullEvery     = 366 * 24 * time.Hour
	DefaultFullEvery = 7 * 24 * time.Hour
	MaxOverlap       = 31 * 24 * time.Hour
)

// Incremental says how a dataset of the mode incremental is read. Cursor is the name of one of the columns of the dataset: the column
// that grows when a row changes (a modification time, or a number that goes up with each change); a row whose cursor is empty is never
// read by an incremental read, only by a whole one. Kind is time (the default) or number. Param is the parameter an http source is asked
// the cursor with (in the query, or in the body of a POST when In says body); a postgres source is asked with a condition on the column.
// Overlap, for a time, reads that much before the cursor, for a source that shows a row some time after its time (a late commit); a row
// read twice changes nothing. FullEvery is how long the last whole read may be old before the next read is a whole one again.
type Incremental struct {
	Cursor    string `json:"cursor"`
	Kind      string `json:"kind,omitempty"`
	Param     string `json:"param,omitempty"`
	In        string `json:"in,omitempty"`
	Overlap   string `json:"overlap,omitempty"`
	FullEvery string `json:"full_every,omitempty"`
}

// OverlapDuration is the overlap of an incremental dataset that was checked; none is zero.
func (n Incremental) OverlapDuration() time.Duration {
	d, _ := time.ParseDuration(n.Overlap)
	return d
}

// FullEveryDuration is how often the dataset is read whole; none is DefaultFullEvery.
func (n Incremental) FullEveryDuration() time.Duration {
	if n.FullEvery == "" {
		return DefaultFullEvery
	}
	d, _ := time.ParseDuration(n.FullEvery)
	return d
}

// IsIncremental says that the dataset is read by a cursor.
func (d Dataset) IsIncremental() bool {
	return d.ReceiveMode == ReceiveIncremental && d.Incremental != nil
}

var cursorParamRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-]{0,63}$`)

// checkIncremental checks the receive mode and the incremental block of a dataset of the adapter.
func (d Dataset) checkIncremental(c *collector, source, adapter, at string) {
	bad := func(field, reason string) {
		c.add(ecAdIncremental, at+ptr(field), Params{"source": source, "dataset": d.ID, "field": field, "reason": reason},
			"source %s, dataset %s: %s: %s", source, d.ID, field, reason)
	}
	n := d.Incremental
	switch {
	case d.ReceiveMode == ReceiveIncremental && n == nil:
		bad("incremental", "a dataset that is received as incremental says how: incremental.cursor is the column that tells what changed")
		return
	case d.ReceiveMode != ReceiveIncremental && n != nil:
		bad("incremental", "only a dataset with receive_mode incremental has an incremental block")
		return
	case n == nil:
		return
	case adapter != AdapterHTTP && adapter != AdapterPostgres:
		bad("receive_mode", "only the http and postgres adapters read by a cursor")
		return
	case d.Helper() || d.IsChild():
		bad("receive_mode", "a dataset that is read for its values, or with the values of a parent, is read whole")
		return
	}
	n.check(d, adapter, bad)
}

// check says what is wrong with the block: the column, the kind, the parameter and the durations.
func (n *Incremental) check(d Dataset, adapter string, bad func(field, reason string)) {
	n.checkColumn(d, bad)
	switch n.Kind {
	case "", CursorTime, CursorNumber:
	default:
		bad("incremental.kind", "is time or number")
	}
	n.checkDurations(bad)
	if adapter == AdapterPostgres {
		if n.Param != "" || n.In != "" {
			bad("incremental.param", "belongs to an http dataset: a postgres dataset is read with a condition on the column")
		}
		return
	}
	n.checkHTTP(d, bad)
}

func (n *Incremental) checkColumn(d Dataset, bad func(field, reason string)) {
	col, found := columnNamed(d, n.Cursor)
	switch {
	case n.Cursor == "" || !found:
		bad("incremental.cursor", "is not the name of a column of the dataset")
	case col.Value != nil:
		bad("incremental.cursor", "is a column that has a constant value, which tells nothing of a change")
	}
}

func (n *Incremental) checkDurations(bad func(field, reason string)) {
	if n.Overlap != "" {
		if dur, err := time.ParseDuration(n.Overlap); err != nil || dur < 0 || dur > MaxOverlap {
			bad("incremental.overlap", "is a duration from 0 to 744h such as 5m")
		} else if n.Kind == CursorNumber {
			bad("incremental.overlap", "is for a cursor that is a time")
		}
	}
	if n.FullEvery != "" {
		if dur, err := time.ParseDuration(n.FullEvery); err != nil || dur < MinFullEvery || dur > MaxFullEvery {
			bad("incremental.full_every", "is a duration from 1m to 8784h such as 168h")
		}
	}
}

func (n *Incremental) checkHTTP(d Dataset, bad func(field, reason string)) {
	switch {
	case n.Param == "" || !cursorParamRe.MatchString(n.Param):
		bad("incremental.param", "is the name of the parameter the cursor is sent in")
	case n.In != "" && n.In != CursorInQuery && n.In != CursorInBody:
		bad("incremental.in", "is query or body")
	case n.In == CursorInBody && (d.Request == nil || d.Request.Method != MethodPost):
		bad("incremental.in", "body is for a dataset that reads with POST")
	case n.In != CursorInBody && d.Request != nil:
		if _, taken := d.Request.Query[n.Param]; taken {
			bad("incremental.param", "is a parameter the query of the request has already")
		}
	}
}

func columnNamed(d Dataset, name string) (Column, bool) {
	for _, c := range d.Columns {
		if c.Name == name {
			return c, true
		}
	}
	return Column{}, false
}

// CursorKind is the kind of the cursor of the dataset: time unless it says number.
func (n Incremental) CursorKind() string {
	if n.Kind == "" {
		return CursorTime
	}
	return n.Kind
}

// cursorStamp is a value of a cursor column as what it is compared by: a time, or a number.
type cursorStamp struct {
	t time.Time
	r *big.Rat
}

var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999Z07",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999",
	"2006-01-02",
}

func parseStamp(kind, text string) (cursorStamp, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return cursorStamp{}, false
	}
	if kind == CursorNumber {
		r, ok := new(big.Rat).SetString(text)
		return cursorStamp{r: r}, ok
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, text); err == nil {
			return cursorStamp{t: t.UTC()}, true
		}
	}
	return cursorStamp{}, false
}

func (a cursorStamp) after(kind string, b cursorStamp) bool {
	if kind == CursorNumber {
		return a.r.Cmp(b.r) > 0
	}
	return a.t.After(b.t)
}

// CursorMax gives the bigger of two cursor values as the text of the one that is bigger, the first when they are equal. A text that is
// not a value of the kind is passed over; with none that is, the result is empty.
func CursorMax(kind, a, b string) string {
	sa, okA := parseStamp(kind, a)
	sb, okB := parseStamp(kind, b)
	switch {
	case !okA && !okB:
		return ""
	case !okA:
		return b
	case !okB:
		return a
	case sb.after(kind, sa):
		return b
	}
	return a
}

// CursorBack is the value a source is asked for rows after, from the cursor the last run kept: a time goes back by the overlap and is
// written as RFC 3339 in UTC, the form every source of a time reads; any other value goes as it was kept. A cursor that is not a value
// of its kind is not one to ask with, and the dataset is read whole then.
func (n Incremental) CursorBack(cursor string) (string, bool) {
	kind := n.CursorKind()
	st, ok := parseStamp(kind, cursor)
	if !ok {
		return "", false
	}
	if kind == CursorNumber {
		return strings.TrimSpace(cursor), true
	}
	return st.t.Add(-n.OverlapDuration()).Format(time.RFC3339Nano), true
}

// CursorState is what the store keeps of an incremental dataset between runs: the cursor the last applied run left (empty when there is
// none) and when the dataset was last read whole (the zero time when never).
type CursorState struct {
	Cursor string
	FullAt time.Time
}

// The ways a dataset is read in a run, as the record of the run says them.
const (
	ReadFull  = "full"
	ReadSince = "since"
)

// ReadPlan is how one dataset is read in a run: whole, or after a cursor. Since is the value the source is asked with, and CursorIn the
// cursor the last run kept (the base the next cursor grows from).
type ReadPlan struct {
	Read     string
	Since    string
	CursorIn string
}

// PlanRead decides how an incremental dataset is read now. It is read whole when a whole read is asked for (a new or changed definition,
// a person who wants the comparison), when there is no cursor yet, when the last whole read is older than full_every, and when the cursor
// kept is not a value of its kind; otherwise after the cursor.
func PlanRead(n Incremental, st CursorState, now time.Time, whole bool) ReadPlan {
	if whole || st.Cursor == "" || st.FullAt.IsZero() || now.Sub(st.FullAt) >= n.FullEveryDuration() {
		return ReadPlan{Read: ReadFull}
	}
	since, ok := n.CursorBack(st.Cursor)
	if !ok {
		return ReadPlan{Read: ReadFull}
	}
	return ReadPlan{Read: ReadSince, Since: since, CursorIn: st.Cursor}
}
