package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-1830]
// A dataset that did not send some values of the steps before in a request is a warning of the outcome: one for the dataset, with how many values there were
// for each reason and the fixed words of the reason. A caller who may not read the words is given the warning with the cause not shown, and the report with the
// counts and no words. No text holds a value.
func TestHnsTheValuesNotSentAreOneWarningOfTheDatasetWithTheCountAndTheReason(t *testing.T) {
	rep := RunReport{Datasets: []ReportDataset{
		{Dataset: "ds_a", Coverage: "complete"},
		{Dataset: "ds_b", Coverage: "incomplete", NotSent: []NotSent{
			{Count: 4, Reason: "a value has a slash or a backslash: take the last part with the transform last_segment"},
			{Count: 2, Reason: "a value has an encoded slash, dot or backslash: take the part you need with last_segment or match"}}},
	}}
	out := OutcomeOf(OutcomeInput{Report: rep})
	if len(out.Warnings) != 1 {
		t.Fatalf("the warnings: %+v", out.Warnings)
	}
	w := out.Warnings[0]
	if w.Code != WarnNotSent || w.Dataset == nil || *w.Dataset != "ds_b" || w.Cause == nil || !w.Cause.Shown || w.Cause.Text == nil ||
		!strings.Contains(*w.Cause.Text, "4 values were not sent in a request: a value has a slash") || !strings.Contains(*w.Cause.Text, "2 values were not sent") {
		t.Errorf("the warning: %+v", w)
	}
	// the other warnings of the run stay, and come first
	kept := OutcomeOf(OutcomeInput{Report: rep, Warnings: []OutcomeWarning{GraphCopyWarning("falkordb_query_failed", "ERR")}})
	if len(kept.Warnings) != 2 || kept.Warnings[0].Code != WarnGraphCopy || kept.Warnings[1].Code != WarnNotSent {
		t.Errorf("the warnings of a run: %+v", kept.Warnings)
	}
	// a caller who may not read the words
	hidden := rep.WithoutSamples()
	if got := hidden.Datasets[1].NotSent; len(got) != 2 || got[0].Count != 4 || got[0].Reason != "" || got[1].Count != 2 {
		t.Errorf("the report without the words: %+v", got)
	}
	if rep.Datasets[1].NotSent[0].Reason == "" {
		t.Error("the report given was changed")
	}
	h := OutcomeOf(OutcomeInput{Report: hidden}).Warnings
	if len(h) != 1 || h[0].Cause == nil || h[0].Cause.Shown || h[0].Cause.Text != nil || h[0].Cause.Code == nil || *h[0].Cause.Code != WarnNotSent {
		t.Errorf("the warning for a caller who may not read: %+v", h)
	}
	// a dataset that sent everything has no warning, and the JSON of a report without the field has none
	if none := OutcomeOf(OutcomeInput{Report: RunReport{Datasets: []ReportDataset{{Dataset: "ds_a"}}}}); len(none.Warnings) != 0 {
		t.Errorf("a dataset with nothing left out: %+v", none.Warnings)
	}
	text, _ := json.Marshal(ReportDataset{Dataset: "ds_a"})
	if strings.Contains(string(text), "not_sent") {
		t.Errorf("a dataset that sent everything has the field: %s", text)
	}
}
