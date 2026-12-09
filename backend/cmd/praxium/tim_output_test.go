package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-977]
func TestTimTheOutputOfARunGivesHowLongEachStepTookInOneLineAndInTheJSON(t *testing.T) {
	res := ingest.FlowResult{End: ingest.RunEnd{Stage: ingest.RunSucceeded}, Report: ingest.RunReportOf(ingest.RunTotals{}, nil),
		Times: ingest.ReportTimes(map[string]int64{ingest.StepIdentify: 7, ingest.StepRead: 40})}
	var out bytes.Buffer
	printRun(&out, cliShown{no: 1, source: "s", kg: "main", res: res})
	if want := "\n  time read=40ms identify=7ms\n"; !strings.Contains(out.String(), want) {
		t.Errorf("the output has no %q:\n%s", want, out.String())
	}
	out.Reset()
	printRunJSON(&out, cliShown{no: 1, source: "s", kg: "main", res: res})
	if want := `"times":[{"step":"read","ms":40},{"step":"identify","ms":7}]`; !strings.Contains(out.String(), want) {
		t.Errorf("the JSON has no %q:\n%s", want, out.String())
	}
	// a run with no times (one that was left) has no line, and an empty list in the JSON
	res.Times = nil
	out.Reset()
	printRun(&out, cliShown{no: 1, source: "s", kg: "main", res: res})
	if strings.Contains(out.String(), "  time ") {
		t.Errorf("a run without times has a time line:\n%s", out.String())
	}
	out.Reset()
	printRunJSON(&out, cliShown{no: 1, source: "s", kg: "main", res: res})
	if !strings.Contains(out.String(), `"times":[]`) {
		t.Errorf("the JSON of a run without times: %s", out.String())
	}
}
