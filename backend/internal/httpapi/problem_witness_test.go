package httpapi

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// checkCommonParams are the keys that the answers add to a field error of any check: the sentence in English, where it is (the item and its document, and the line
// and column of a text), so the catalogue names them once for all codes of a check, in the description of the route.
var checkCommonParams = []string{"message", "item", "document", "line", "column"}

// checkParams are the codes of the checks of a definition (the tables of the ingestion and of the kinds) with the keys of their params: a field error of a
// check names one of them, and not a code of the problems.
// kindFamilies are the first words of the codes of the checks of the other kinds of definition (saved queries, objectives, alert rules, edge definitions, type
// overlays): their table is in the unit that checks them, and its own test holds it, so here the code is known by its family and its params are not held.
var kindFamilies = []string{"saved_query.", "objective.", "alert_rule.", "edge_definition.", "type_overlay."}

var checkParams = func() map[string][]string {
	m := map[string][]string{}
	for _, c := range ingestsvc.DefinitionCheckCodes() {
		m[c.Code] = c.Params
	}
	for code, keys := range m {
		m[code] = append(slices.Clone(keys), checkCommonParams...)
	}
	return m
}()

// Every problem any test of this package makes the server send is held to the catalogue (ADR-0225, REQ-1322): the code is in it, and the params of the problem
// and of its field errors are keys the catalogue lists for the code. The run fails after the last test, with the list of what was off.
var (
	witnessMu       sync.Mutex
	witnessFindings = map[string]bool{}
)

func witness(code string, params map[string]any, errs []fieldError) {
	check := func(where, code string, params map[string]any) {
		var keys []string
		if entry, ok := contract.LookupProblem(code); ok {
			keys = entry.Params
		} else if got, ok := checkParams[code]; ok {
			keys = got
		} else if slices.ContainsFunc(kindFamilies, func(f string) bool { return strings.HasPrefix(code, f) }) {
			return
		} else {
			note(where + ": the code " + code + " is outside the catalogue")
			return
		}
		for k := range params {
			if !slices.Contains(keys, k) {
				note(fmt.Sprintf("%s: %s has the param %q, which the catalogue does not list (%s)", where, code, k, strings.Join(keys, ",")))
			}
		}
	}
	check("problem", code, params)
	for _, e := range errs {
		check("error of "+code, e.Code, e.Params)
	}
}

func note(s string) {
	witnessMu.Lock()
	witnessFindings[s] = true
	witnessMu.Unlock()
}

// TestMain holds the run to the catalogue: the run ends in a panic after the last test, with the list of what was off, when every test passed.
func TestMain(m *testing.M) {
	problemWitness = witness
	code := m.Run()
	if len(witnessFindings) > 0 && code == 0 {
		var list []string
		for s := range witnessFindings {
			list = append(list, s)
		}
		sort.Strings(list)
		panic("the problems the server sent are not what the catalogue of error codes says (ADR-0225):\n  " + strings.Join(list, "\n  "))
	}
}

// problemOf reads the error of an error body (ADR-0253: {"error": {...}}); a body that is not one reads as an empty error.
func problemOf(body []byte) contract.ErrorObject {
	var a contract.ErrorAnswer
	_ = json.Unmarshal(body, &a)
	return a.Error
}
