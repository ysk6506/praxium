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
