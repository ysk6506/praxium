package proposalcheck

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

func entry(kind string, op definitions.Op, body string) definitions.BranchEntry {
	return definitions.BranchEntry{ItemID: "i-" + kind, Kind: kind, Name: kind, Op: op, Body: []byte(body)}
}

func baseOf(kind, body string) func(string) (definitions.ResolvedItem, bool) {
	return func(id string) (definitions.ResolvedItem, bool) {
		if id != "i-"+kind {
			return definitions.ResolvedItem{}, false
		}
		return definitions.ResolvedItem{ItemID: id, Kind: kind, Name: kind, Body: []byte(body)}, true
	}
}

const (
	fileSource = `{"id":"s","adapter":"file","datasets":[{"id":"d","parser":"csv","natural_key":["a"],"columns":[{"name":"a"}]}]}`
	httpSource = `{"id":"s","adapter":"http","connection":{"base_url":"https://api.example.test"},"datasets":[{"id":"d","request":{"path":"/a"},"natural_key":["a"],"columns":[{"name":"a"}]}]}`
)

// [REQ-220] Each kind of item has the grade of its change, and a floor holds whatever the KG says.
func TestGradesOfTheKindsOfItems(t *testing.T) {
	cases := []struct {
		name  string
		in    Input
		grade Grade
		code  string
		floor bool
	}{
		{"new file source", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpAdd, fileSource)}}, R2, CodeSourceDatasets, false},
		{"new source with a connection", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpAdd, httpSource)}}, R3, CodeConnection, true},
		{"source gets a connection", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpModify, httpSource)}, Base: baseOf("source", fileSource)}, R3, CodeConnection, true},
		{"source renamed", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpModify, fileSource[:len(`{"id":"s",`)]+`"name":"S",`+fileSource[len(`{"id":"s",`):])}, Base: baseOf("source", fileSource)}, R0, CodeDisplayOnly, false},
		{"source disabled", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpModify, fileSource[:len(`{"id":"s",`)]+`"disabled":true,`+fileSource[len(`{"id":"s",`):])}, Base: baseOf("source", fileSource)}, R2, CodeSourceSwitch, false},
		{"source ranked", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpModify, fileSource[:len(`{"id":"s",`)]+`"rank":2,`+fileSource[len(`{"id":"s",`):])}, Base: baseOf("source", fileSource)}, R2, CodeSourceSwitch, false},
		{"source removed", Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpRemove, "")}, Base: baseOf("source", fileSource)}, R3, CodeItemRemoved, false},
		{"unknown kind", Input{Entries: []definitions.BranchEntry{entry("notification_rule", definitions.OpAdd, `{}`)}}, R3, CodeKindUnknown, true},
		{"body that is no mapping", Input{Entries: []definitions.BranchEntry{entry("mapping", definitions.OpAdd, `{"bogus":1}`)}}, R3, CodeUnreadable, true},
		{"overlay added", Input{Entries: []definitions.BranchEntry{entry("type_overlay", definitions.OpAdd, `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.server"},"properties":[]}`)}}, R1, CodeOverlayChange, false},
	}
	for _, c := range cases {
		r := Assess(c.in)
		if r.Grade != c.grade || len(r.Reasons) != 1 || r.Reasons[0].Code != c.code || r.Reasons[0].Floor != c.floor {
			t.Errorf("%s: want %s %s floor=%v, got %+v", c.name, c.grade, c.code, c.floor, r)
		}
	}
}

// [REQ-220] The grade of a proposal is the highest of its items, a change that reaches much is R3 and what a grade asks of the approvals follows it.
func TestHighestGradeWideReachAndNeed(t *testing.T) {
	small := []definitions.BranchEntry{entry("source", definitions.OpAdd, fileSource), {ItemID: "n", Kind: "source", Op: definitions.OpModify, Body: []byte(fileSource)}}
	if r := Assess(Input{Entries: small[:1]}); r.Grade != R2 || r.Need.Count != 1 || len(r.Need.Roles) != 0 {
		t.Fatalf("R2 asks one approval: %+v", r)
	}
	r := Assess(Input{Entries: []definitions.BranchEntry{entry("source", definitions.OpAdd, fileSource), entry("source2", definitions.OpAdd, `{}`)}})
	if r.Grade != R3 || r.Floor != R3 || r.Need.Count != 2 || r.Need.Roles[0] != "admin" {
		t.Fatalf("one R3 item makes the proposal R3: %+v", r)
	}
	wide := Reach{Types: []string{"A", "B", "C", "D", "E", "F"}}
	e := entry("source", definitions.OpModify, `{"id":"s","adapter":"file","disabled":true,"datasets":[{"id":"d","parser":"csv","natural_key":["a"],"columns":[{"name":"a"}]}]}`)
	r = Assess(Input{Entries: []definitions.BranchEntry{e}, Base: baseOf("source", fileSource), Reach: func(string) Reach { return wide }})
	if r.Grade != R3 || r.Reasons[0].Code != CodeWideReach || r.Reasons[0].Floor || len(r.Types) != 6 {
		t.Fatalf("a wide reach is R3 without being a floor: %+v", r)
	}
	if !(R0.Rank() < R1.Rank() && R1.Rank() < R2.Rank() && R2.Rank() < R3.Rank()) {
		t.Fatal("the grades are in order")
	}
}

func ptr(n int) *int { return &n }

// [REQ-219] The declared intent is set against the dry run, and only what was declared is compared.
func TestCompareIntent(t *testing.T) {
	d := DryRun{Adds: 1, Modifies: 2, KGEffect: definitions.KGEffectChange, Types: []string{"Rack", "Server"}}
	if rep := CompareIntent(nil, d); rep.Declared || len(rep.Differences) != 0 {
		t.Fatalf("nothing declared: %+v", rep)
	}
	ok := CompareIntent(&definitions.Intent{KGEffect: definitions.KGEffectChange, Adds: ptr(1), Affects: []string{"Server", "Rack"}}, d)
	if !ok.Matches || !ok.Declared {
		t.Fatalf("a declaration that holds: %+v", ok)
	}
	bad := CompareIntent(&definitions.Intent{KGEffect: definitions.KGEffectNone, Modifies: ptr(5), Removes: ptr(0), Affects: []string{"Server", "Switch"}}, d)
	got := map[string]int{}
	for _, df := range bad.Differences {
		got[df.Field]++
	}
	if bad.Matches || got["kg_effect"] != 1 || got["modifies"] != 1 || got["removes"] != 0 || got["affects"] != 2 {
		t.Fatalf("the differences: %+v", bad.Differences)
	}
	if dr := DryRunOf([]definitions.BranchEntry{{Op: definitions.OpAdd}, {Op: definitions.OpRemove}}, Risk{}); dr.Adds != 1 || dr.Removes != 1 || dr.KGEffect != definitions.KGEffectNone {
		t.Fatalf("dry run: %+v", dr)
	}
}

// [REQ-221] A dry run is kept under the key of its branch, main line and baseline; another key is another run. The budget of a principal
// runs out within a day and comes back the next.
func TestCacheKeysAndBudget(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewCache(2)
	k := Key("b1", "h1", "base")
	if _, ok := c.Get(k); ok {
		t.Fatal("empty")
	}
	c.Put(k, 1, now)
	if v, ok := c.Get(k); !ok || v.(int) != 1 || c.Hits() != 1 {
		t.Fatal("kept")
	}
	if _, ok := c.Get(Key("b1", "h2", "base")); ok {
		t.Fatal("the main line moved: another key")
	}
	c.Put(Key("b2", "h1", "base"), 2, now.Add(time.Second))
	c.Put(Key("b3", "h1", "base"), 3, now.Add(2*time.Second))
	if _, ok := c.Get(k); ok {
		t.Fatal("the oldest goes when there are too many")
	}
	b := NewBudget(2)
	if !b.Spend("ada", now) || !b.Spend("ada", now) || b.Spend("ada", now) {
		t.Fatal("two runs a day")
	}
	if !b.Spend("grace", now) {
		t.Fatal("another principal has its own")
	}
	if !b.Spend("ada", now.Add(24*time.Hour)) {
		t.Fatal("the next day")
	}
}

func overlayWith(sensitivity string) string {
	prop := `{"id":"pr.org.server.a","name":"org.a","value_type":"vt.string","change_class":"slow","attr_no":100001`
	if sensitivity != "" {
		prop += `,"sensitivity":"` + sensitivity + `"`
	}
	return `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.server"},"properties":[` + prop + `}]}`
}

// [REQ-220] [REQ-173] [ADR-0208] A sensitivity that goes up is R2 (what a caller below the grade sees is taken away and a copy kept outside the KG may hold the values of
// before), one that goes down is R3, and a change of an overlay that keeps every sensitivity is R1.
func TestGradeOfAnOverlayThatChangesASensitivity(t *testing.T) {
	base := baseOf("type_overlay", overlayWith(""))
	cases := []struct {
		name  string
		after string
		grade Grade
		code  string
	}{
		{"raised", overlayWith("restricted"), R2, CodeSensitivityUp},
		{"raised to confidential", overlayWith("confidential"), R2, CodeSensitivityUp},
		{"as it was", overlayWith(""), R1, CodeOverlayChange},
	}
	for _, c := range cases {
		r := Assess(Input{Entries: []definitions.BranchEntry{entry("type_overlay", definitions.OpModify, c.after)}, Base: base})
		if r.Grade != c.grade || len(r.Reasons) != 1 || r.Reasons[0].Code != c.code || r.Reasons[0].Floor {
			t.Errorf("%s: want %s %s, got %+v", c.name, c.grade, c.code, r)
		}
	}
	lowered := Assess(Input{Entries: []definitions.BranchEntry{entry("type_overlay", definitions.OpModify, overlayWith("open"))}, Base: baseOf("type_overlay", overlayWith("confidential"))})
	if lowered.Grade != R3 || lowered.Reasons[0].Code != CodeSensitivityDown {
		t.Fatalf("a sensitivity that goes down: %+v", lowered)
	}
}

func overlayScoped(scopeKey bool, more ...string) string {
	prop := `{"id":"pr.org.server.a","name":"org.a","value_type":"vt.string","change_class":"slow","attr_no":100001`
	if scopeKey {
		prop += `,"scope_key":true`
	}
	props := prop + `}`
	for _, m := range more {
		props += "," + m
	}
	return `{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.server"},"properties":[` + props + `]}`
}

// [REQ-220] [REQ-1230] [ADR-0217] A property that becomes a scope key (by a change or from the start, in a new overlay or a new property) opens what grants that name it
// as an object condition cover, which nobody is told of: R3 and a floor. One that stops being a scope key closes it: R2. A change that keeps the scope keys is R1.
// A source that is switched on or off or ranked differently changes what feeds the KG and which value wins: R2.
func TestGradeOfAnOverlayThatSwitchesAScopeKey(t *testing.T) {
	newProp := `{"id":"pr.org.server.b","name":"org.b","value_type":"vt.string","change_class":"slow","attr_no":100002`
	cases := []struct {
		name       string
		before     string
		op         definitions.Op
		after      string
		grade      Grade
		code, kind string
		floor      bool
	}{
		{"switched on", overlayScoped(false), definitions.OpModify, overlayScoped(true), R3, CodeScopeKeyOn, "", true},
		{"switched off", overlayScoped(true), definitions.OpModify, overlayScoped(false), R2, CodeScopeKeyOff, "", false},
		{"kept on", overlayScoped(true), definitions.OpModify, overlayScoped(true), R1, CodeOverlayChange, "", false},
		{"new scope key property in a changed overlay", overlayScoped(false), definitions.OpModify, overlayScoped(false, newProp+`,"scope_key":true}`), R3, CodeScopeKeyOn, "", true},
		{"new property that is no scope key", overlayScoped(false), definitions.OpModify, overlayScoped(false, newProp+`}`), R1, CodeOverlayChange, "", false},
		{"new overlay with a scope key", "", definitions.OpAdd, overlayScoped(true), R3, CodeScopeKeyOn, "", true},
		{"new overlay without one", "", definitions.OpAdd, overlayScoped(false), R1, CodeOverlayChange, "", false},
	}
	for _, c := range cases {
		in := Input{Entries: []definitions.BranchEntry{entry("type_overlay", c.op, c.after)}}
		if c.before != "" {
			in.Base = baseOf("type_overlay", c.before)
		}
		r := Assess(in)
		if r.Grade != c.grade || len(r.Reasons) != 1 || r.Reasons[0].Code != c.code || r.Reasons[0].Floor != c.floor {
			t.Errorf("%s: want %s %s floor=%v, got %+v", c.name, c.grade, c.code, c.floor, r)
		}
	}
}

// [REQ-220] [REQ-163] [ADR-0208] The entry of a removal that a branch kept as the ID of the item alone is graded by the kind of the item of the main line: a saved
// query that is removed is R2 and an edge definition that is removed is R2, not the R3 of a kind that is not known.
func TestARemovalIsGradedByTheKindOfTheItemItRemoves(t *testing.T) {
	head := map[string]definitions.ResolvedItem{
		"sq.q": {ItemID: "sq.q", Kind: definitions.KindSavedQuery, Name: "q"}, "ed.e": {ItemID: "ed.e", Kind: definitions.KindEdgeDefinition, Name: "e"}}
	base := func(id string) (definitions.ResolvedItem, bool) { it, ok := head[id]; return it, ok }
	for id, want := range map[string]string{"sq.q": CodeQueryRemoved, "ed.e": CodeEdgeChanged} {
		r := Assess(Input{Entries: []definitions.BranchEntry{{ItemID: id, Op: definitions.OpRemove}}, Base: base})
		if r.Grade != R2 || r.Reasons[0].Code != want || r.Reasons[0].Kind == "" {
			t.Errorf("%s: %+v", id, r)
		}
	}
}

// [ADR-0208] The saved queries and the edge definitions that read what a change reaches are told with the reason and are not counted towards the wide reach.
func TestQueriesThatReadWhatAChangeReachesAreNotCountedInTheWideReach(t *testing.T) {
	var qs []string
	for i := 0; i < 30; i++ {
		qs = append(qs, fmt.Sprintf("sq.q%d", i))
	}
	many := Reach{Types: []string{"A"}, Dependents: []string{"m1"}, Queries: qs}
	if r := wideOf(t, many); r.Grade == R3 {
		t.Fatalf("30 queries that read one type are no wide reach: %+v", r)
	}
	wide := Reach{Types: []string{"A"}, Queries: qs}
	for i := 0; i <= DefaultLimits.WideDependents; i++ {
		wide.Dependents = append(wide.Dependents, fmt.Sprintf("m%d", i))
	}
	r := wideOf(t, wide)
	if r.Grade != R3 || r.Reasons[0].Code != CodeWideReach || !strings.Contains(r.Reasons[0].Message, "30 saved query") {
		t.Fatalf("11 mappings are a wide reach and the queries are told: %+v", r)
	}
}

// wideOf grades a modification of a source whose reach is the given one.
func wideOf(t *testing.T, reach Reach) Risk {
	t.Helper()
	e := entry("source", definitions.OpModify, `{"id":"s","adapter":"file","disabled":true,"datasets":[{"id":"d","parser":"csv","natural_key":["a"],"columns":[{"name":"a"}]}]}`)
	return Assess(Input{Entries: []definitions.BranchEntry{e}, Base: baseOf("source", fileSource), Reach: func(string) Reach { return reach }})
}

// [REQ-1283] [ADR-0219] a removal that takes away what an objective or a rule of the alerts is about says so in its reason, and is R2 at least whatever the removal
// alone would be; a change that is no removal does not.
func TestARemovalThatBreaksAnObjectiveIsTold(t *testing.T) {
	grade := func(kind string, op definitions.Op, reach Reach) Risk {
		e := entry(kind, op, `{"id":"x"}`)
		return Assess(Input{Entries: []definitions.BranchEntry{e}, Base: baseOf(kind, `{"id":"x"}`), Reach: func(string) Reach { return reach }})
	}
	breaking := Reach{Monitors: []string{"ob.racks", "ar.racks"}, Breaking: []string{"ob.racks", "ar.racks"}}
	for _, kind := range []string{"mapping", "objective"} {
		r := grade(kind, definitions.OpRemove, breaking)
		if r.Grade.Rank() < R2.Rank() || !strings.Contains(r.Reasons[0].Message, "ob.racks, ar.racks") {
			t.Errorf("a removed %s that breaks monitors: %+v", kind, r)
		}
		if plain := grade(kind, definitions.OpRemove, Reach{}); strings.Contains(plain.Reasons[0].Message, "judge nothing") {
			t.Errorf("a removal that breaks none says it does: %+v", plain)
		}
	}
	if m := grade("objective", definitions.OpModify, breaking); strings.Contains(m.Reasons[0].Message, "judge nothing") {
		t.Errorf("a modification is not a removal: %+v", m)
	}
}

// [REQ-1343] [ADR-0232] A change of a scope key that grants with an object condition on it are about tells how many they are and is R3 at least: a scope key that
// is switched off, renamed or removed, and one that is switched on (R3 already) says it with the count. A change that no grant is about keeps the grade of its kind,
// and a server that cannot count the grants (no port) grades by the kind alone. The port is asked for the old and the new name of a renamed key, once.
func TestAChangeOfAScopeKeyTellsTheGrantsThatNameIt(t *testing.T) {
	renamed := strings.Replace(overlayScoped(true), `"name":"org.a"`, `"name":"org.a2"`, 1)
	cases := []struct {
		name   string
		before string
		op     definitions.Op
		after  string
		grants int
		grade  Grade
		code   string
		told   string
		asked  []string
	}{
		{"switched off, 3 grants", overlayScoped(true), definitions.OpModify, overlayScoped(false), 3, R3, CodeScopeKeyOff, "3 grant(s)", []string{"org.a"}},
		{"switched off, none", overlayScoped(true), definitions.OpModify, overlayScoped(false), 0, R2, CodeScopeKeyOff, "", []string{"org.a"}},
		{"switched on, 2 grants", overlayScoped(false), definitions.OpModify, overlayScoped(true), 2, R3, CodeScopeKeyOn, "2 grant(s)", []string{"org.a"}},
		{"renamed, 1 grant", overlayScoped(true), definitions.OpModify, renamed, 1, R3, CodeScopeKeyGrants, "1 grant(s)", []string{"org.a", "org.a2"}},
		{"renamed, none", overlayScoped(true), definitions.OpModify, renamed, 0, R1, CodeOverlayChange, "", []string{"org.a", "org.a2"}},
		{"removed with its overlay, 4 grants", overlayScoped(true), definitions.OpRemove, "", 4, R3, CodeItemRemoved, "4 grant(s)", []string{"org.a"}},
		{"added with a scope key, 1 grant", "", definitions.OpAdd, overlayScoped(true), 1, R3, CodeScopeKeyOn, "1 grant(s)", []string{"org.a"}},
		{"removed property that was a scope key, 5 grants", overlayScoped(true, `{"id":"pr.org.server.b","name":"org.b","value_type":"vt.string","change_class":"slow","attr_no":100002}`), definitions.OpModify,
			`{"schema_version":1,"kind":"type_overlay","target":{"kind":"object_type","id":"ot.server"},"properties":[{"id":"pr.org.server.b","name":"org.b","value_type":"vt.string","change_class":"slow","attr_no":100002}]}`,
			5, R3, CodePropertyGone, "5 grant(s)", []string{"org.a"}},
		{"no scope key at all", overlayScoped(false), definitions.OpModify, strings.Replace(overlayScoped(false), `"name":"org.a"`, `"name":"org.a2"`, 1), 9, R1, CodeOverlayChange, "", nil},
	}
	for _, c := range cases {
		var asked []string
		in := Input{Entries: []definitions.BranchEntry{entry("type_overlay", c.op, c.after)}, ScopeGrants: func(names []string) int { asked = append(asked, names...); return c.grants }}
		if c.before != "" {
			in.Base = baseOf("type_overlay", c.before)
		}
		r := Assess(in)
		if r.Grade != c.grade || len(r.Reasons) != 1 || r.Reasons[0].Code != c.code {
			t.Errorf("%s: want %s %s, got %+v", c.name, c.grade, c.code, r)
			continue
		}
		if c.told != "" && (!strings.Contains(r.Reasons[0].Message, c.told) || !r.Reasons[0].Floor || r.Need.Count != 2) {
			t.Errorf("%s: the reason says the grants and is a floor of R3: %+v", c.name, r)
		}
		if c.told == "" && strings.Contains(r.Reasons[0].Message, "grant(s)") {
			t.Errorf("%s: no grant is told: %+v", c.name, r)
		}
		if strings.Join(asked, ",") != strings.Join(c.asked, ",") {
			t.Errorf("%s: asked %v, want %v", c.name, asked, c.asked)
		}
	}
	// no port: the grade of the kind alone
	in := Input{Entries: []definitions.BranchEntry{entry("type_overlay", definitions.OpModify, overlayScoped(false))}, Base: baseOf("type_overlay", overlayScoped(true))}
	if r := Assess(in); r.Grade != R2 || r.Reasons[0].Code != CodeScopeKeyOff {
		t.Errorf("without the count: %+v", r)
	}
}
