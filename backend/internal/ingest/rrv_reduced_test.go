package ingest

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-1971] [REQ-1970]
// A dataset whose read was slowed by the source is one warning of the outcome with the code rate_reduced: how many answers asked for it, which status, how long
// the read waited, and the rate before and after. A caller who may not read the words is given the warning with the cause not shown and the report with the
// status and the number of answers only. A dataset that was not slowed has no warning and no field.
func TestRrvARateTheSourceReducedIsOneWarningOfTheDatasetWithWhyAndHowMuch(t *testing.T) {
	rr := &RateReduced{Status: 429, Answers: 3, WaitedSeconds: 6, RequestsPerSecondFrom: 5, RequestsPerSecondTo: 2.5, ConcurrentFrom: 3, ConcurrentTo: 1}
	rep := RunReport{Datasets: []ReportDataset{{Dataset: "ds_a", Coverage: "complete"}, {Dataset: "ds_b", Coverage: "complete", RateReduced: rr}}}
	out := OutcomeOf(OutcomeInput{Report: rep})
	if len(out.Warnings) != 1 {
		t.Fatalf("the warnings: %+v", out.Warnings)
	}
	w := out.Warnings[0]
	if w.Code != WarnRateReduced || w.Dataset == nil || *w.Dataset != "ds_b" || w.Cause == nil || !w.Cause.Shown || w.Cause.Text == nil {
		t.Fatalf("the warning: %+v", w)
	}
	for _, want := range []string{"429", "3 answers", "6 seconds", "from 5 to 2.5 requests a second", "from 3 to 1 requests at once"} {
		if !strings.Contains(*w.Cause.Text, want) {
			t.Errorf("the words lack %q: %s", want, *w.Cause.Text)
		}
	}
	// it does not end or fail the run: it is one more warning after the others
	kept := OutcomeOf(OutcomeInput{Report: rep, Warnings: []OutcomeWarning{GraphCopyWarning("falkordb_query_failed", "ERR")}})
	if len(kept.Warnings) != 2 || kept.Warnings[0].Code != WarnGraphCopy || kept.Warnings[1].Code != WarnRateReduced {
		t.Errorf("the warnings of a run: %+v", kept.Warnings)
	}
	// a caller who may not read the words: the status and the number of answers stay, and the numbers of the connection go
	hidden := rep.WithoutSamples()
	if got := hidden.Datasets[1].RateReduced; got == nil || got.Status != 429 || got.Answers != 3 || got.ConcurrentFrom != 0 || got.RequestsPerSecondFrom != 0 || got.WaitedSeconds != 0 {
		t.Errorf("the report without the words: %+v", got)
	}
	if rep.Datasets[1].RateReduced.ConcurrentFrom != 3 {
		t.Error("the report given was changed")
	}
	h := OutcomeOf(OutcomeInput{Report: hidden}).Warnings
	if len(h) != 1 || h[0].Cause == nil || h[0].Cause.Shown || h[0].Cause.Text != nil || h[0].Cause.Code == nil || *h[0].Cause.Code != WarnRateReduced {
		t.Errorf("the warning for a caller who may not read: %+v", h)
	}
	// a dataset that was not slowed has no warning, and no field in its JSON
	if none := OutcomeOf(OutcomeInput{Report: RunReport{Datasets: []ReportDataset{{Dataset: "ds_a"}}}}); len(none.Warnings) != 0 {
		t.Errorf("a dataset that was not slowed: %+v", none.Warnings)
	}
	text, _ := json.Marshal(ReportDataset{Dataset: "ds_a"})
	if strings.Contains(string(text), "rate_reduced") {
		t.Errorf("a dataset that was not slowed has the field: %s", text)
	}
}
