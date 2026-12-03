package ingest_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-795]
// A run whose KG does not write with the definition set the run reads by ends as a setting (ADR-0156), with its code and words of its own
// that say what to do next and hold nothing of the error's words: a KG ahead of the run, a KG that cannot be brought to the run's set, and
// a lease that is still refused for the definitions.
func TestRhsARunWhoseKGWritesWithOtherDefinitionsEndsAsASettingWithWhatToDo(t *testing.T) {
	generic := ingest.RunErrorReason(kernel.Errorf(kernel.CodeInvalidValue, "x"))
	seen := map[string]bool{generic: true}
	for _, c := range []struct {
		code kernel.Code
		word string
	}{
		{ingest.CodeKGDefinitionsAhead, "ahead"},
		{ingest.CodeKGDefinitionsNotMoved, "could not be brought"},
		{graph.CodeLeaseDefinitionsDiffer, "other definitions"},
	} {
		err := kernel.Errorf(c.code, "KG kg-rhs SV1")
		if class, code := ingest.ClassifyRunError(err); class != ingest.EndConfig || code != string(c.code) {
			t.Errorf("%s is %s/%s", c.code, class, code)
		}
		words := ingest.RunErrorReason(err)
		if !strings.Contains(words, c.word) || !strings.Contains(words, "run again") || strings.Contains(words, "SV1") || seen[words] {
			t.Errorf("%s keeps the words %q", c.code, words)
		}
		seen[words] = true
	}
}
