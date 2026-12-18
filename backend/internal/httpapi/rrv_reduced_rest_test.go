package httpapi_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-1971] [REQ-1970]
// The warning of a dataset whose read the source slowed is made from the report once: a run and the list of runs give it with its words to a caller who may
// inspect the source, and to a caller who may not they give it with the cause not shown and the report with the status and the answers only.
func TestRrvTheRateTheSourceReducedIsAWarningOfTheRunAndTheListAndTheirWordsOnlyToWhoMayInspect(t *testing.T) {
	edit := func(r *ingestsvc.Run) {
		r.Report.Datasets = append(r.Report.Datasets, ingestsvc.ReportDataset{Dataset: "ds_drives", Coverage: "complete",
			RateReduced: &ingestsvc.RateReduced{Status: 429, Answers: 2, WaitedSeconds: 4, RequestsPerSecondFrom: 5, RequestsPerSecondTo: 2.5, ConcurrentFrom: 3, ConcurrentTo: 1}})
	}
	for _, path := range []string{"/v1/sync-runs/R-000007", "/v1/sync-runs"} {
		first := func(role access.Role) (map[string]any, map[string]any) {
			e := wroServerOf(t, role, edit)
			r := e.sscGet(path)
			if r.status != 200 {
				t.Fatalf("%s: %d %s", path, r.status, r.body)
			}
			data := r.json(t)["data"]
			if list, ok := data.([]any); ok {
				data = list[0]
			}
			run := data.(map[string]any)
			warnings, _ := run["warnings"].([]any)
			if len(warnings) != 1 {
				t.Fatalf("%s %s: the warnings are %v", path, role, warnings)
			}
			var line map[string]any
			if report, ok := run["report"].(map[string]any); ok {
				for _, d := range report["datasets"].([]any) {
					if d.(map[string]any)["dataset"] == "ds_drives" {
						line = d.(map[string]any)
					}
				}
			}
			return warnings[0].(map[string]any), line
		}
		w, line := first(access.RoleOperator)
		cause, _ := w["cause"].(map[string]any)
		text, _ := cause["text"].(string)
		if w["code"] != "rate_reduced" || w["dataset"] != "ds_drives" || cause["shown"] != true || !strings.Contains(text, "429") || !strings.Contains(text, "from 5 to 2.5 requests a second") {
			t.Errorf("%s: an operator is given %v", path, w)
		}
		if line != nil {
			if rr, _ := line["rate_reduced"].(map[string]any); rr["status"] != 429.0 || rr["answers"] != 2.0 || rr["waited_seconds"] != 4.0 || rr["concurrent_from"] != 3.0 {
				t.Errorf("%s: the report of an operator: %v", path, line)
			}
		}
		w, line = first(access.RoleViewer)
		cause, _ = w["cause"].(map[string]any)
		if w["code"] != "rate_reduced" || w["dataset"] != "ds_drives" || cause["shown"] != false || cause["text"] != nil || cause["code"] != "rate_reduced" {
			t.Errorf("%s: a viewer is given %v", path, w)
		}
		if line != nil {
			if rr, _ := line["rate_reduced"].(map[string]any); rr["status"] != 429.0 || rr["answers"] != 2.0 || rr["concurrent_from"] != nil || rr["waited_seconds"] != nil {
				t.Errorf("%s: the report of a viewer: %v", path, line)
			}
		}
	}
}
