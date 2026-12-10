package consumers

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the history of who reads what (ADR-0201). The callers, the types and the numbers are made up.

var t0 = time.Date(2030, 3, 1, 12, 0, 0, 0, time.UTC)

type lines struct {
	log *access.MemoryAuditLog
}

func newLines() *lines { return &lines{log: access.NewMemoryAuditLog(0, nil)} }

func (l *lines) read(action, actor string, ago time.Duration, kg string, reads ...access.TypeRead) {
	e := access.AuditEntry{At: t0.Add(-ago), Actor: actor, ActorKind: "system_account", Action: action, TargetKind: "tool", TargetID: "kg_get", KG: kg,
		Outcome: access.OutcomeOK, Detail: map[string]any{access.ReadsKey: access.ReadsDetail(reads)}}
	_ = l.log.Append(context.Background(), e)
}

func (l *lines) query(actor string, ago time.Duration, kind, id, outcome string) {
	_ = l.log.Append(context.Background(), access.AuditEntry{At: t0.Add(-ago), Actor: actor, Action: access.ActionQueryAudit, TargetKind: kind, TargetID: id, Outcome: outcome})
}

func collect(t *testing.T, l *lines, days int) *History {
	t.Helper()
	h, err := Collect(context.Background(), l.log, t0.AddDate(0, 0, -days), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func world() *lines {
	l := newLines()
	day := 24 * time.Hour
	l.read(access.ActionMCPRead, "agent-1", 1*day, "main", access.TypeRead{Type: "PhysicalServer", Attributes: []string{"name", "model"}})
	l.read(access.ActionMCPRead, "agent-1", 2*day, "main", access.TypeRead{Type: "PhysicalServer", Attributes: []string{"name"}}, access.TypeRead{Type: "Rack"})
	l.read(access.ActionRESTRead, "ada", 3*day, "main", access.TypeRead{Type: "Rack", Attributes: []string{"name"}})
	l.read(access.ActionRESTRead, "ada", 60*day, "main", access.TypeRead{Type: "Site"})
	l.query("agent-2", 1*day, "saved_query", "rack-power", access.OutcomeOK)
	l.query("agent-2", 2*day, "saved_query", "rack-power", access.OutcomeRefused)
	l.query("agent-2", 2*day, "statement", "abc123", access.OutcomeOK)
	return l
}

// [REQ-186]
// The history sums the reads of the window by who, over which channel, of what: the number of calls, the first and last time, the KGs. A read outside the
// window and a call that was refused are not in it; a free-form statement is only counted.
func TestTheHistorySumsTheReadsOfTheWindow(t *testing.T) {
	h := collect(t, world(), 30)
	byKey := map[string]Use{}
	for _, u := range h.Uses() {
		byKey[fmt.Sprintf("%s/%s/%s/%s/%s%s", u.Actor, u.Channel, u.Kind, u.Type, u.Attribute, u.SavedQuery)] = u
	}
	if u := byKey["agent-1/mcp/attribute/PhysicalServer/name"]; u.Reads != 2 || !u.LastAt.Equal(t0.Add(-24*time.Hour)) || !u.FirstAt.Equal(t0.Add(-48*time.Hour)) || !reflect.DeepEqual(u.KGs, []string{"main"}) {
		t.Errorf("name of the servers: %+v", u)
	}
	if u := byKey["agent-1/mcp/type/Rack/"]; u.Reads != 1 {
		t.Errorf("the rack by type only: %+v", u)
	}
	if _, has := byKey["ada/rest/type/Site/"]; has {
		t.Errorf("a read of 60 days ago is outside a window of 30")
	}
	if u := byKey["agent-2/saved_query/saved_query//rack-power"]; u.Reads != 1 {
		t.Errorf("a saved query that was called once and refused once: %+v", u)
	}
	if h.AdHoc != 1 || h.Lines != 6 {
		t.Errorf("one free-form statement is counted, and lines are read: %d %d", h.AdHoc, h.Lines)
	}
	if wide := collect(t, world(), 90); len(wide.Uses()) <= len(h.Uses()) {
		t.Errorf("a longer window holds more")
	}
}

// [REQ-189]
// A window longer than a page is read whole, and one that is longer than the bound says it was cut.
func TestALongWindowIsReadPageByPageAndTheBoundIsSaid(t *testing.T) {
	l := newLines()
	for i := 0; i < 25; i++ {
		l.read(access.ActionMCPRead, "agent-1", time.Duration(i)*time.Minute, "main", access.TypeRead{Type: "Rack"})
	}
	defer func(p int, m int) { pageSize, maxScan = p, m }(pageSize, maxScan)
	pageSize = 4
	h := collect(t, l, 1)
	if u := h.Uses()[0]; u.Reads != 25 || h.Lines != 25 || h.Truncated {
		t.Fatalf("all 25 over pages of 4: %+v lines %d truncated %v", u, h.Lines, h.Truncated)
	}
	maxScan = 8
	if h = collect(t, l, 1); !h.Truncated || h.Lines > 8 {
		t.Errorf("the bound: lines %d truncated %v", h.Lines, h.Truncated)
	}
}

// [REQ-186]
// Who a change reaches: the callers that read the type or the attributes it names, the saved queries (called or not) that read them, and the groups
// among them. A change of one attribute does not reach a caller that read other attributes of the type.
func TestWhoAChangeReaches(t *testing.T) {
	h := collect(t, world(), 30)
	queries := QueryReads{
		"rack-power": {{Type: "Rack", Attributes: []string{"name"}}, {Type: "Lag"}},
		"server-fw":  {{Type: "PhysicalServer", Attributes: []string{"firmware"}}},
		"sites":      {{Type: "Site"}},
	}
	isGroup := func(t string) bool { return t == "Lag" }
	r := h.ReadersOf([]Affected{{Type: "Rack"}, {Type: "Lag"}}, queries, isGroup)
	if len(r.Consumers) != 2 || r.Consumers[0].Actor != "ada" || r.Consumers[1].Actor != "agent-1" {
		t.Fatalf("consumers: %+v", r.Consumers)
	}
	if a := r.Consumers[0]; !reflect.DeepEqual(a.Attributes, []string{"Rack.name"}) || !reflect.DeepEqual(a.Channels, []string{"rest"}) || a.Reads != 2 {
		t.Errorf("ada: %+v", a)
	}
	if len(r.SavedQueries) != 1 || r.SavedQueries[0].ID != "rack-power" || r.SavedQueries[0].Calls != 1 || !reflect.DeepEqual(r.SavedQueries[0].Callers, []string{"agent-2"}) ||
		!reflect.DeepEqual(r.SavedQueries[0].Groups, []string{"Lag"}) {
		t.Errorf("saved queries: %+v", r.SavedQueries)
	}
	if len(r.Groups) != 1 || r.Groups[0].Type != "Lag" || !reflect.DeepEqual(r.Groups[0].SavedQueries, []string{"rack-power"}) {
		t.Errorf("groups: %+v", r.Groups)
	}
	only := h.ReadersOf([]Affected{{Type: "PhysicalServer", Attributes: []string{"model"}}}, queries, isGroup)
	if len(only.Consumers) != 1 || only.Consumers[0].Actor != "agent-1" || len(only.SavedQueries) != 0 {
		t.Errorf("one attribute: %+v", only)
	}
	if none := h.ReadersOf([]Affected{{Type: "Switch"}}, queries, isGroup); len(none.Consumers) != 0 || len(none.SavedQueries) != 0 || len(none.Groups) != 0 {
		t.Errorf("a type nobody reads: %+v", none)
	}
}

// [REQ-189]
// What nobody read: a type, the attributes of a type that was read but not used, and a feed whose type and attributes all went unread. A saved query that
// was called reads what its text names.
func TestWhatNobodyReads(t *testing.T) {
	h := collect(t, world(), 30)
	p := Produced{
		Types: []string{"PhysicalServer", "Rack", "Site", "Lag", "Switch"},
		Attributes: []AttributeRef{{"PhysicalServer", "name"}, {"PhysicalServer", "model"}, {"PhysicalServer", "serial"}, {"Rack", "name"}, {"Rack", "u_height"},
			{"Site", "name"}},
		Feeds: []FeedRef{{ID: "f_servers", ObjectType: "PhysicalServer", Attributes: []string{"name", "serial"}}, {ID: "f_sites", ObjectType: "Site", Attributes: []string{"name"}},
			{ID: "f_lag", ObjectType: "Lag"}},
	}
	u := h.UnreadOf(p, QueryReads{"rack-power": {{Type: "Lag"}}})
	if !reflect.DeepEqual(u.Types, []string{"Site", "Switch"}) {
		t.Errorf("types: %v", u.Types)
	}
	if !reflect.DeepEqual(u.Attributes, []AttributeRef{{"PhysicalServer", "serial"}, {"Rack", "u_height"}}) {
		t.Errorf("attributes: %v", u.Attributes)
	}
	if len(u.Feeds) != 1 || u.Feeds[0].ID != "f_sites" {
		t.Errorf("feeds: %+v (a feed is read when its type or an attribute of it is; the lag feed is read by the saved query)", u.Feeds)
	}
	if again := h.UnreadOf(p, nil); len(again.Types) != 3 || again.Feeds[len(again.Feeds)-1].ID != "f_sites" {
		t.Errorf("without the text of the queries the saved query reads nothing: %+v", again)
	}
}

// [REQ-186]
// The text of a saved query names the types it reads by the names of their views and the attributes by their names; strings and comments are not read.
func TestWhatASavedQueryReadsFromItsText(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	sql := `SELECT s.name, s."serial_number" /* model */ FROM physical_server s JOIN rack r ON r.id = s.id WHERE s.name = 'rack' -- site
	AND $1::text <> $$ site $$`
	got := StaticReads(sql, reg)
	want := map[string][]string{}
	for _, r := range got {
		want[r.Type] = r.Attributes
	}
	if len(want["PhysicalServer"]) == 0 || want["PhysicalServer"][0] != "name" || len(want["Rack"]) == 0 {
		t.Fatalf("read: %+v", got)
	}
	if _, has := want["Site"]; has {
		t.Errorf("a word in a string or a comment is not a read: %+v", got)
	}
	for _, r := range got {
		for _, a := range r.Attributes {
			if a == "model" {
				t.Errorf("a word in a comment: %+v", r)
			}
		}
	}
	if StaticReads("SELECT 1", reg) != nil || StaticReads("SELECT * FROM physical_server", nil) != nil {
		t.Errorf("no type, no read; no model, no read")
	}
}

// The name of the view of a type is the one the query schema gives it.
func TestTheViewNameIsTheOneOfTheQuerySchema(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, ty := range reg.ObjectTypes() {
		if ViewName(ty.Name) != pgschema.TypeViewName(ty.Name) {
			t.Fatalf("%s: %s and %s", ty.Name, ViewName(ty.Name), pgschema.TypeViewName(ty.Name))
		}
	}
}

// [REQ-189]
// Each kind of line has its own bound: a kind with many lines does not take the place of another, so the saved query that was called is still seen when
// the reads of REST are past their bound. The history says which kind it cut (ADR-0209).
func TestEachKindOfLineHasItsOwnBound(t *testing.T) {
	l := newLines()
	for i := 0; i < 12; i++ {
		l.read(access.ActionRESTRead, "ada", time.Duration(i)*time.Minute, "main", access.TypeRead{Type: "Rack"})
	}
	l.read(access.ActionMCPRead, "agent-1", time.Minute, "main", access.TypeRead{Type: "Site"})
	l.query("agent-2", time.Minute, "saved_query", "rack-power", access.OutcomeOK)
	defer func(p int, m int) { pageSize, maxScan = p, m }(pageSize, maxScan)
	pageSize, maxScan = 4, 8
	h := collect(t, l, 1)
	if !h.Truncated || !reflect.DeepEqual(h.TruncatedRecords, []string{access.ActionRESTRead}) {
		t.Fatalf("only the REST reads were cut: %v %v", h.Truncated, h.TruncatedRecords)
	}
	var sawSite, sawQuery bool
	rest := 0
	for _, u := range h.Uses() {
		sawSite = sawSite || u.Type == "Site"
		sawQuery = sawQuery || u.SavedQuery == "rack-power"
		if u.Channel == ChannelREST && u.Kind == KindType {
			rest = u.Reads
		}
	}
	if !sawSite || !sawQuery || rest != 8 || h.Lines != 10 {
		t.Errorf("the other kinds are read whole (site %v, query %v), the REST reads up to the bound (%d), lines %d", sawSite, sawQuery, rest, h.Lines)
	}
	// a kind with exactly as many lines as the bound is not cut
	maxScan = 12
	if h = collect(t, l, 1); h.Truncated || len(h.TruncatedRecords) != 0 || h.Lines != 14 {
		t.Errorf("12 lines under a bound of 12: %v %v lines %d", h.Truncated, h.TruncatedRecords, h.Lines)
	}
}

// [REQ-189]
// When the history lost lines nothing is judged unread: what no kept line read waits as undetermined, what a kept line read is read in either case, and a
// history that was whole answers as before (ADR-0209).
func TestNothingIsJudgedUnreadFromAHistoryThatLostLines(t *testing.T) {
	l := newLines()
	for i := 0; i < 6; i++ {
		l.read(access.ActionMCPRead, "agent-1", time.Duration(i)*time.Minute, "main", access.TypeRead{Type: "Rack", Attributes: []string{"name"}})
	}
	p := Produced{Types: []string{"Rack", "Site"}, Attributes: []AttributeRef{{"Rack", "name"}, {"Rack", "u_height"}, {"Site", "name"}},
		Feeds: []FeedRef{{ID: "f_sites", ObjectType: "Site", Attributes: []string{"name"}}, {ID: "f_racks", ObjectType: "Rack", Attributes: []string{"name"}}}}
	whole := collect(t, l, 1).UnreadOf(p, nil)
	if !reflect.DeepEqual(whole.Types, []string{"Site"}) || len(whole.Attributes) != 1 || len(whole.Undetermined.Types) != 0 || whole.Undetermined.Attributes == nil {
		t.Fatalf("a whole history: %+v", whole)
	}
	defer func(p int, m int) { pageSize, maxScan = p, m }(pageSize, maxScan)
	pageSize, maxScan = 4, 4
	cut := collect(t, l, 1)
	if !cut.Truncated {
		t.Fatal("the history was cut")
	}
	u := cut.UnreadOf(p, nil)
	if len(u.Types) != 0 || len(u.Attributes) != 0 || len(u.Feeds) != 0 {
		t.Errorf("nothing is unread from a cut history: %+v", u)
	}
	if !reflect.DeepEqual(u.Undetermined.Types, []string{"Site"}) || !reflect.DeepEqual(u.Undetermined.Attributes, []AttributeRef{{"Rack", "u_height"}}) ||
		len(u.Undetermined.Feeds) != 1 || u.Undetermined.Feeds[0].ID != "f_sites" {
		t.Errorf("what no kept line read waits: %+v", u.Undetermined)
	}
}

// [REQ-189] [REQ-586]
// A statement that the server made for a built-in read is no free-form statement: a line of that kind from before they were kept out of the record, and the
// line of a refusal of the database, are not counted as ad hoc.
func TestABuiltinStatementIsNotAFreeFormStatement(t *testing.T) {
	l := newLines()
	l.query("agent-2", time.Minute, "statement", "abc123", access.OutcomeOK)
	_ = l.log.Append(context.Background(), access.AuditEntry{At: t0.Add(-time.Minute), Actor: "ada", Action: access.ActionQueryAudit, TargetKind: access.TargetStatement,
		TargetID: "def456", Outcome: access.OutcomeOK, Detail: map[string]any{"path": "builtin"}})
	_ = l.log.Append(context.Background(), access.AuditEntry{At: t0.Add(-time.Minute), Actor: "ada", Action: access.ActionQueryAudit, TargetKind: access.TargetBuiltinRead,
		TargetID: "def456", Outcome: access.OutcomeDenied, Detail: map[string]any{"path": "builtin"}})
	if h := collect(t, l, 1); h.AdHoc != 1 {
		t.Errorf("one free-form statement of three lines: %d", h.AdHoc)
	}
}
