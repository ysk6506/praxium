package contract

import (
	"slices"
	"strings"
	"testing"
)

// [REQ-1322]
// Every code of the catalogue has a row of params, no row is for a code that is not in the catalogue, and the keys of a row are plain and not repeated.
func TestEveryProblemCodeHasItsParams(t *testing.T) {
	codes := map[string]bool{}
	for _, p := range ProblemCodes() {
		codes[p.Code] = true
		row, ok := problemParams[p.Code]
		if !ok {
			t.Errorf("%s has no row in problemParams: write its keys, or an empty list", p.Code)
		}
		if p.Params == nil || len(p.Params) != len(row) {
			t.Errorf("%s: the entry of the catalogue has the params %v, the table %v", p.Code, p.Params, row)
		}
		sorted := slices.Clone(row)
		slices.Sort(sorted)
		if len(slices.Compact(sorted)) != len(row) {
			t.Errorf("%s: a key is listed twice in %v", p.Code, row)
		}
		for _, k := range row {
			if k == "" || k != strings.ToLower(k) {
				t.Errorf("%s: the key %q is not a lower-case name", p.Code, k)
			}
		}
	}
	for code := range problemParams {
		if !codes[code] {
			t.Errorf("problemParams has a row for %q, which is not in the catalogue", code)
		}
	}
}
