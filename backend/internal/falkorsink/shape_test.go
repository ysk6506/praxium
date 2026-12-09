package falkorsink

import (
	"reflect"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// A value is a scalar property: a number as a number with the unit of a quantity beside it as <name>_unit, a time as its text, a list of
// scalars as a list, anything else as JSON text, a value that is not there as no property, and a property above open is not copied.
//
// [REQ-462]
func TestValuesBecomeScalarProperties(t *testing.T) {
	fx, err := graph.NewFixture()
	if err != nil {
		t.Fatal(err)
	}
	s := newShaper(fx.Reg)
	prop := func(name string, kind model.BaseKind, unit string, sens model.Sensitivity) model.Property {
		return model.Property{Name: name, ValueType: model.BaseValueTypeID(kind), Unit: unit, Sensitivity: sens}
	}
	cases := []struct {
		name string
		p    model.Property
		v    any
		want map[string]any
	}{
		{"integer", prop("rack_units", model.BaseInteger, "", ""), int64(42), map[string]any{"rack_units": int64(42)}},
		{"quantity text", prop("clock", model.BaseQuantity, "ghz", ""), "2.5", map[string]any{"clock": 2.5, "clock_unit": "ghz"}},
		{"quantity whole", prop("memory", model.BaseQuantity, "gib", ""), "512", map[string]any{"memory": int64(512), "memory_unit": "gib"}},
		{"quantity map", prop("disk", model.BaseQuantity, "gb", ""), map[string]any{"value": "10", "unit": "tb"}, map[string]any{"disk": int64(10), "disk_unit": "tb"}},
		{"number", prop("ratio", model.BaseNumber, "", ""), "0.25", map[string]any{"ratio": 0.25}},
		{"time", prop("seen", model.BaseTime, "", ""), "2030-01-01T00:00:00Z", map[string]any{"seen": "2030-01-01T00:00:00Z"}},
		{"bool", prop("active", model.BaseBoolean, "", ""), true, map[string]any{"active": true}},
		{"list of scalars", prop("tags", model.BaseList, "", ""), []any{"a", "b"}, map[string]any{"tags": []any{"a", "b"}}},
		{"list of maps", prop("ports", model.BaseList, "", ""), []any{map[string]any{"n": int64(1)}}, map[string]any{"ports": `[{"n":1}]`}},
		{"map", prop("extra", model.BaseMap, "", ""), map[string]any{"k": "v"}, map[string]any{"extra": `{"k":"v"}`}},
		{"nothing", prop("empty", model.BaseString, "", ""), nil, map[string]any{}},
		{"confidential", prop("secret_note", model.BaseString, "", model.SensitivityConfidential), "x", map[string]any{}},
		{"restricted", prop("restricted_note", model.BaseString, "", model.SensitivityRestricted), "x", map[string]any{}},
		{"not a name", prop("Bad Name", model.BaseString, "", ""), "x", map[string]any{}},
	}
	for _, c := range cases {
		got := map[string]any{}
		s.put(got, c.p, c.v)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %#v, want %#v", c.name, got, c.want)
		}
	}
	if _, ok := number("x1"); ok {
		t.Error("a text that is no number must not become one")
	}
}

// The reader refuses what a server must not be trusted to send, and the fake lists its graphs.
//
// [REQ-461]
func TestAServerErrorIsAnErrorAndGraphsAreListed(t *testing.T) {
	if (&serverError{text: "ERR x"}).Error() != "ERR x" || truncate("abcdef", 3) != "abc..." || truncate("ab", 3) != "ab" {
		t.Fatal("the text of a server error")
	}
	f := NewFake(t, "", "")
	c, err := Dial(t.Context(), Config{Addr: f.Addr()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Query(t.Context(), "b", "CREATE INDEX FOR (n:`A`) ON (n.praxium_id)", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Query(t.Context(), "b", "CREATE INDEX FOR (n:`A`) ON (n.praxium_id)", nil); err == nil {
		t.Fatal("the fake answers that the index is there")
	}
	if got := f.Graphs(); !reflect.DeepEqual(got, []string{"b"}) {
		t.Fatalf("graphs %v", got)
	}
}
