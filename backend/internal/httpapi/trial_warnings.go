package httpapi

import (
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// trialReport is the report a trial keeps, as its reader may read it, and the warnings the outcome of the trial has (ADR-0250): they are made from the report as
// the warnings of a run are, so that a dataset that was not read whole says why on the trial as it does on a run. A reader who may not read the words of the
// source (the lines that could not be read, why values were not sent) is given the counts only, with the same rule as for a run (sight.go).
func trialReport(raw json.RawMessage, inspect bool) (any, []ingestsvc.OutcomeWarning) {
	var rep ingestsvc.Report
	if len(raw) == 0 || json.Unmarshal(raw, &rep) != nil {
		return rawOrNil(raw), ingestsvc.OutcomeOf(ingestsvc.OutcomeInput{}).Warnings
	}
	if !inspect {
		rep = rep.WithoutSamples()
	}
	return reportView(rep), ingestsvc.OutcomeOf(ingestsvc.OutcomeInput{Report: rep}).Warnings
}
