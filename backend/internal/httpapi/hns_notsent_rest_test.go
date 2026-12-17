package httpapi_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// [REQ-1830] [REQ-1810]
// The warning of a dataset that did not send some values is made from the report once: a run and the list of runs give it with its words to a caller who may
// inspect the source, and to a caller who may not they give it with the cause not shown, and the report has the counts and no words.
func TestHnsTheValuesNotSentAreAWarningOfTheRunAndTheListAndTheirWordsOnlyToWhoMayInspect(t *testing.T) {
	const reason = "a value has a slash or a backslash, which a step of a path has not: take the last part of a link with the transform last_segment"
	edit := func(r *ingestsvc.Run) {
		r.Report.Datasets = append(r.Report.Datasets, ingestsvc.ReportDataset{Dataset: "ds_drives", Coverage: "incomplete", NotSent: []ingestsvc.NotSent{{Count: 4, Reason: reason}}})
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
		if w["code"] != "values_not_sent" || w["dataset"] != "ds_drives" || cause["shown"] != true || !strings.Contains(text, "4 values were not sent") || !strings.Contains(text, "last_segment") {
			t.Errorf("%s: an operator is given %v", path, w)
		}
		if line != nil && line["not_sent"].([]any)[0].(map[string]any)["reason"] != reason {
			t.Errorf("%s: the report of an operator: %v", path, line)
		}
		w, line = first(access.RoleViewer)
		cause, _ = w["cause"].(map[string]any)
		if w["code"] != "values_not_sent" || w["dataset"] != "ds_drives" || cause["shown"] != false || cause["text"] != nil || cause["code"] != "values_not_sent" {
			t.Errorf("%s: a viewer is given %v", path, w)
		}
		if line != nil {
			if n := line["not_sent"].([]any)[0].(map[string]any); n["count"] != 4.0 || n["reason"] != "" {
				t.Errorf("%s: the report of a viewer: %v", path, line)
			}
		}
	}
}
