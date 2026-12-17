package httpapi

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// [REQ-1855]
// The blockers of the approval of a decision about two objects each say what a person does about them.
func TestFpsEveryBlockerOfTheApprovalOfADecisionHasASentence(t *testing.T) {
	for _, b := range []string{kgread.BlockerCannotReadBoth, kgread.BlockerScopeWidens} {
		if m := duplicateBlockerMessage(b); !strings.Contains(m, "approver") {
			t.Errorf("%s: %q", b, m)
		}
	}
}
