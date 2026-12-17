package kernel

import (
	"fmt"
	"strconv"
	"strings"
)

// The ids of the runs and the trials of a source are numbers in the store and prefixed text on the API (ADR-0253 decision 4), as the ids of the proposals
// (P-000001) and the branches are: R-000007 is the run 7 and T-000003 the trial 3. A caller sends the id as it read it; a bare number is not an id.
const (
	// RunPrefix begins the id of a run of a source.
	RunPrefix = "R-"
	// TrialPrefix begins the id of a trial ingest.
	TrialPrefix = "T-"
)

// RunRef is the id of the run with this number as the API says it.
func RunRef(no int64) string { return ref(RunPrefix, no) }

// TrialRef is the id of the trial ingest with this number as the API says it.
func TrialRef(no int64) string { return ref(TrialPrefix, no) }

func ref(prefix string, no int64) string { return fmt.Sprintf("%s%06d", prefix, no) }

// ParseRunRef reads the number of a run from its id; false for text that is no id of a run (a bare number among them).
func ParseRunRef(text string) (int64, bool) { return parseRef(RunPrefix, text) }

// ParseTrialRef reads the number of a trial from its id; false for text that is no id of a trial.
func ParseTrialRef(text string) (int64, bool) { return parseRef(TrialPrefix, text) }

// parseRef takes the digits after the prefix: R-7 and R-000007 name the same run, and nothing else is accepted (no sign, no space, no other prefix).
func parseRef(prefix, text string) (int64, bool) {
	digits, ok := strings.CutPrefix(text, prefix)
	if !ok || digits == "" || len(digits) > 18 {
		return 0, false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	no, err := strconv.ParseInt(digits, 10, 64)
	return no, err == nil && no > 0
}
