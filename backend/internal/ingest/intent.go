package ingest

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// IntentMismatchPrefix begins the reason of a source_conflict between what was configured and what was observed (ADR-0199 decision 2,
// REQ-106): a difference between the intent and the state is a thing to know, not only a value to drop. No kind of problem is added (ADR-0122
// did the same for the links); a reader that groups the conflicts tells these apart with IsIntentMismatch.
const IntentMismatchPrefix = "intent and observation differ: "

// IntentPrefix is the beginning of the reason of a conflict between two values of the given bases: IntentMismatchPrefix when one was
// configured and the other observed, nothing otherwise.
func IntentPrefix(a, b model.Basis) string {
	if (a == model.BasisConfigured && b == model.BasisObserved) || (a == model.BasisObserved && b == model.BasisConfigured) {
		return IntentMismatchPrefix
	}
	return ""
}

// IsIntentMismatch says whether the reason of a problem is that of a conflict between a configured and an observed value.
func IsIntentMismatch(reason string) bool { return strings.HasPrefix(reason, IntentMismatchPrefix) }
