package ingestsvc

import (
	"errors"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-714]
// A run that cannot be driven keeps the meaning of its class and not the words of its error, and the take-over passes over a run only
// when it is not this server's to take any more.
func TestSvcRulesOfARunThatCannotBeDriven(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range ingest.EndClasses() {
		words := reasonOf(c)
		if words == "" || seen[words] {
			t.Errorf("the class %s keeps %q", c, words)
		}
		seen[words] = true
	}
	for _, code := range []kernel.Code{ingest.CodeRunHeld, ingest.CodeRunLeaseLost, ingest.CodeRunStage, kernel.CodeNotFound} {
		if err := passOver(kernel.Errorf(code, "x")); err != nil {
			t.Errorf("%s is not passed over: %v", code, err)
		}
	}
	broken := errors.New("broken")
	if passOver(broken) != broken {
		t.Error("an error of the database is passed over")
	}
	if out, err := checkAccept([]string{ingest.GuardMassLoss, ingest.GuardFirstApply, ingest.GuardMassLoss}); err != nil || len(out) != 2 || out[0] != ingest.GuardFirstApply {
		t.Errorf("the safeguards accepted: %v %v", out, err)
	}
	if _, err := checkAccept([]string{"not_a_reason"}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a reason the safeguards do not give is accepted: %v", err)
	}
	if e := (&OpenRunError{Existing: 7, err: kernel.Errorf(ingest.CodeRunOpen, "the run 7")}); !strings.Contains(e.Error(), "the run 7") || kernel.CodeOf(e) != ingest.CodeRunOpen {
		t.Errorf("the error of a source with a run: %q %s", e.Error(), kernel.CodeOf(e))
	}
}
