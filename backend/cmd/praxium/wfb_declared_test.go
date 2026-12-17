package main

import (
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// Every answer a wfb test gets from the server is held to the contract: the route is one the contract has, and the status, the headers and the body are ones its operation
// declares for it. A route that answers what it does not declare fails the test that called it, so a new write route cannot answer a 422 or a 404 the contract does not say.
// Every helper starts with wfb.

type wfbOperation struct {
	method, path string
	pattern      *regexp.Regexp
	literals     int
}

var (
	wfbOnce       sync.Once
	wfbContract   *contract.Validator
	wfbOperations []wfbOperation
	wfbHolder     = regexp.MustCompile(`\{[^}]+\}`)
)

func wfbLoadContract(t *testing.T) {
	t.Helper()
	wfbOnce.Do(func() {
		doc, err := contract.ParseDocument(contract.OpenAPI())
		if err != nil {
			t.Fatal(err)
		}
		if wfbContract, err = contract.NewValidator(doc, true); err != nil {
			t.Fatal(err)
		}
		for _, op := range doc.Operations() {
			parts := wfbHolder.Split(op.Path, -1)
			var re strings.Builder
			re.WriteString("^")
			for i, p := range parts {
				if i > 0 {
					re.WriteString("[^/]+")
				}
				re.WriteString(regexp.QuoteMeta(p))
			}
			re.WriteString("$")
			wfbOperations = append(wfbOperations, wfbOperation{method: op.Method, path: op.Path, pattern: regexp.MustCompile(re.String()), literals: len(strings.Join(parts, ""))})
		}
	})
}

// wfbTemplateOf finds the route of the contract a request is for: the one with the most literal letters among those its method and path fit.
func wfbTemplateOf(method, path string) (string, bool) {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	best, found := wfbOperation{}, false
	for _, op := range wfbOperations {
		if op.method == method && op.pattern.MatchString(path) && (!found || op.literals > best.literals) {
			best, found = op, true
		}
	}
	return best.path, found
}

// wfbPathKnown says whether some operation of the contract, of any method, is for the path.
func wfbPathKnown(path string) bool {
	if i := strings.IndexByte(path, '?'); i >= 0 {
		path = path[:i]
	}
	for _, op := range wfbOperations {
		if op.pattern.MatchString(path) {
			return true
		}
	}
	return false
}

// wfbHeld holds one answer to the contract and says what is wrong with it.
func wfbHeld(t *testing.T, method, path string, r wfbReply) {
	t.Helper()
	wfbLoadContract(t)
	template, ok := wfbTemplateOf(method, path)
	if !ok {
		if r.status == http.StatusMethodNotAllowed && wfbPathKnown(path) {
			return // a method the route does not have is refused by the server, and the contract has no operation for it
		}
		t.Errorf("%s %s: the contract has no such route", method, path)
		return
	}
	headers := map[string]string{}
	for k := range r.header {
		headers[strings.ToLower(k)] = r.header.Get(k)
	}
	if err := wfbContract.ValidateResponse(method, template, r.status, r.header.Get("Content-Type"), headers, []byte(r.text)); err != nil {
		t.Errorf("%s %s answered what the contract does not declare: %v", method, path, err)
	}
}

// [REQ-1910]
// The statuses a route of the product can answer are the statuses its contract declares: the tests of the routes of this change hold every answer to it, and this one pins
// that the check sees a status that is not declared.
func TestWfbTheContractDeclaresWhatTheRoutesAnswer(t *testing.T) {
	wfbLoadContract(t)
	template, ok := wfbTemplateOf(http.MethodPost, "/v1/system-accounts/sa_1:rotate-token")
	if !ok || template != "/v1/system-accounts/{account_id}:rotate-token" {
		t.Fatalf("the route is not found by its path: %q, %v", template, ok)
	}
	headers := map[string]string{}
	if err := wfbContract.ValidateResponse(http.MethodPost, template, http.StatusTeapot, "application/problem+json", headers, []byte(`{}`)); err == nil {
		t.Error("a status the route does not declare was accepted")
	}
}
