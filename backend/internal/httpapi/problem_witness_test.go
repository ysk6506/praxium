package httpapi

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// Every problem any test of this package makes the server send is held to the catalogue (ADR-0225, REQ-1322): the code is in it, and the params of the problem
// and of its field errors are keys the catalogue lists for the code. The run fails after the last test, with the list of what was off.
var (
	witnessMu       sync.Mutex
	witnessFindings = map[string]bool{}
)

func witness(code string, params map[string]any, errs []fieldError) {
	check := func(where, code string, params map[string]any) {
		entry, ok := contract.LookupProblem(code)
		if !ok {
			note(where + ": the code " + code + " is outside the catalogue")
			return
		}
		for k := range params {
			if !slices.Contains(entry.Params, k) {
				note(fmt.Sprintf("%s: %s has the param %q, which the catalogue does not list (%s)", where, code, k, strings.Join(entry.Params, ",")))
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

func TestMain(m *testing.M) {
	problemWitness = witness
	code := m.Run()
	if len(witnessFindings) > 0 && code == 0 {
		var list []string
		for s := range witnessFindings {
			list = append(list, s)
		}
		sort.Strings(list)
		fmt.Fprintln(os.Stderr, "the problems the server sent are not what the catalogue of error codes says (ADR-0225):\n  "+strings.Join(list, "\n  "))
		code = 1
	}
	os.Exit(code)
}
