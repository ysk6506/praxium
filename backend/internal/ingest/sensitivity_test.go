package ingest

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// A refinement gives a column the sensitivity of the columns it was made from: the highest of them for a column made of several,
// the column's own for what is kept, rewritten or renamed.
// [REQ-173]
func TestRefinementCarriesTheSensitivityOfTheColumnsItReads(t *testing.T) {
	in := colSens{"a": model.SensitivityOpen, "b": model.SensitivityRestricted, "c": model.SensitivityConfidential}
	out := refineSens(Refinement{ID: "r", Input: "d", Ops: []Op{
		{Op: OpConcat, Columns: []string{"a", "b"}, Into: []string{"ab"}, Separator: "-"},
		{Op: OpSplitColumn, Column: "c", Separator: ",", Into: []string{"c1", "c2"}},
		{Op: OpRegexExtract, Column: "a", Pattern: "(.)", Into: []string{"a1"}},
		{Op: OpLookupReplace, Column: "b", Table: map[string]string{"x": "y"}, Into: []string{"b2"}},
		{Op: OpReplace, Column: "c", Func: FuncTrim},
		{Op: OpSelectRename, Columns: []string{"ab", "c1", "a1", "b2", "c"}, Rename: map[string]string{"c": "secret"}},
	}}, in)
	want := colSens{"ab": model.SensitivityRestricted, "c1": model.SensitivityConfidential, "a1": model.SensitivityOpen,
		"b2": model.SensitivityRestricted, "secret": model.SensitivityConfidential}
	if len(out) != len(want) {
		t.Fatalf("columns = %v, want %v", out, want)
	}
	for k, v := range want {
		if out[k] != v {
			t.Errorf("column %s is %q, want %q", k, out[k], v)
		}
	}
	if in["a"] != model.SensitivityOpen || len(in) != 3 {
		t.Errorf("the input was changed: %v", in)
	}
}

// An attribute that reads a column more sensitive than itself is refused when the mapping is compiled, and
// it is let pass only with a reason; a mapping with a reason is one the admin alone approves.
// [REQ-173]
func TestAnAttributeIsNotLessSensitiveThanItsColumnWithoutAReason(t *testing.T) {
	reg := newRig(t, laSource, laMapping(laLink(laRackLink, ""))).runner.Reg
	src, err := ParseSource(strings.NewReader(strings.Replace(laSource, `{"name":"rack_name"`, `{"name":"rack_name","sensitivity":"confidential"`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	const base = `{"attribute":"name","column":"rack_name"}`
	for name, c := range map[string]struct {
		attr string
		ok   bool
	}{
		"no reason":    {base, false},
		"with reason":  {`{"attribute":"name","column":"rack_name","lower_sensitivity":"the rack name is a label on the door"}`, true},
		"blank reason": {`{"attribute":"name","column":"rack_name","lower_sensitivity":"  "}`, false},
	} {
		text := strings.Replace(laMapping(laLink(laRackLink, "")), base, c.attr, 1)
		m, err := ParseMapping(strings.NewReader(text))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, err = Compile(reg, src, m)
		if c.ok != (err == nil) || (!c.ok && !strings.Contains(err.Error(), "sensitivity")) {
			t.Errorf("%s: %v, want ok=%v", name, err, c.ok)
		}
		if got := MappingLowersSensitivity([]byte(text)); got != (c.attr != base && c.ok) {
			t.Errorf("%s: MappingLowersSensitivity = %v", name, got)
		}
	}
}
