package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

// The tests of the value transforms (ADR-0239). Every helper here begins with hlt.

func hltRun(t *testing.T, steps string, in string) (string, bool) {
	t.Helper()
	var st []TransformStep
	if err := json.Unmarshal([]byte(steps), &st); err != nil {
		t.Fatal(err)
	}
	tr, err := compileTransform(st)
	if err != nil {
		t.Fatal(err)
	}
	return tr.apply(in)
}

// [REQ-1446]
// Each operation of the list does what the table of the ADR says, and a result that has no value is no value, not an error.
func TestHltEveryOperationDoesWhatTheListSays(t *testing.T) {
	for _, c := range []struct {
		name, steps, in, want string
		ok                    bool
	}{
		{"trim", `["trim"]`, "  a b \n", "a b", true},
		{"lower and upper", `["upper","lower"]`, "AbC", "abc", true},
		{"last segment of a path with a query", `["last_segment"]`, "/api/v1/systems/7?x=1", "7", true},
		{"last segment with a slash at the end and a fragment", `["last_segment"]`, "/a/b/c/#top", "c", true},
		{"last segment of nothing", `["last_segment"]`, "///", "", false},
		{"prefix and suffix", `[{"op":"prefix","text":"sys-"},{"op":"suffix","text":".x"}]`, "7", "sys-7.x", true},
		{"match takes the first group", `[{"op":"match","pattern":"^sys-([0-9]+)$"}]`, "sys-42", "42", true},
		{"match without a group takes the match", `[{"op":"match","pattern":"[0-9]+"}]`, "a42b", "42", true},
		{"match that does not match", `[{"op":"match","pattern":"^x$"}]`, "y", "", false},
		{"match of an input over 4 KiB", `[{"op":"match","pattern":"a"}]`, strings.Repeat("a", MaxTransformInput+1), "", false},
		{"map", `[{"op":"map","table":{"1":"up","2":"down"}}]`, "2", "down", true},
		{"map with a default", `[{"op":"map","table":{"1":"up"},"default":"unknown"}]`, "9", "unknown", true},
		{"map without a default", `[{"op":"map","table":{"1":"up"}}]`, "9", "", false},
		{"epoch seconds", `["epoch_seconds"]`, "1700000000", "2023-11-14T22:13:20Z", true},
		{"epoch millis", `["epoch_millis"]`, "1700000000123", "2023-11-14T22:13:20.123Z", true},
		{"epoch of a text that is no integer", `["epoch_seconds"]`, "1.5", "", false},
		{"epoch out of the years", `["epoch_seconds"]`, "99999999999999", "", false},
		{"a chain stops at the step that has no value", `[{"op":"match","pattern":"^x$"},"lower"]`, "y", "", false},
	} {
		got, ok := hltRun(t, c.steps, c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// [REQ-1447]
// A transform that is too long, has an unknown operation, lacks an argument or has one it does not take, or has a pattern RE2 does not
// read is refused when the definition is checked, at the step that is wrong; and a step with no argument is written as its name.
func TestHltATransformThatCannotBeUsedIsRefusedWhereItIs(t *testing.T) {
	for name, steps := range map[string]string{
		"four steps":          `["trim","trim","trim","trim"]`,
		"unknown operation":   `["reverse"]`,
		"prefix with no text": `[{"op":"prefix"}]`,
		"text where no text":  `[{"op":"trim","text":"x"}]`,
		"bad pattern":         `[{"op":"match","pattern":"("}]`,
		"a pattern of 257":    `[{"op":"match","pattern":"` + strings.Repeat("a", 257) + `"}]`,
		"an empty table":      `[{"op":"map","table":{}}]`,
		"a name without args": `["map"]`,
	} {
		var st []TransformStep
		if err := json.Unmarshal([]byte(steps), &st); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := compileTransform(st); err == nil {
			t.Errorf("%s: was used", name)
		}
	}
	b, err := json.Marshal([]TransformStep{{Op: OpTrim}, {Op: OpPrefix, Text: "a"}})
	if err != nil || string(b) != `["trim",{"op":"prefix","text":"a"}]` {
		t.Errorf("%s %v", b, err)
	}
	var st TransformStep
	if err := json.Unmarshal([]byte(`{"op":"trim","extra":1}`), &st); err == nil {
		t.Error("a field a step does not have was read")
	}
}
