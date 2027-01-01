package main

import (
	"net/http"
	"testing"
)

// [REQ-2058] [REQ-2063]
// The run that computes a KG anew after the upgrade says in the API how many objects it merged and split and how many children went into another; a run that computed no
// KG anew has the field with no value.
func TestUpbTheRunOfTheUpgradeSaysItsSummaryInTheAPI(t *testing.T) {
	s := upbRig(t)
	upbBeta3(t, s, nil)
	upbUpgrade(t, s)
	upgrade := upbText(t, s, `SELECT run_no::text FROM sync_run WHERE jsonb_path_exists(counts, '$.**.upgrade ? (@.merged >= 0)') ORDER BY run_no LIMIT 1`)
	a := s.splCall(t, http.MethodGet, "/v1/sync-runs/R-"+upbRunDigits(upgrade), "", "")
	if a.status != http.StatusOK || irwAt(a.doc, "data", "upgrade", "merged") != float64(2) || irwAt(a.doc, "data", "upgrade", "split") != float64(0) || irwAt(a.doc, "data", "upgrade", "children") != float64(1) {
		t.Errorf("the summary of the upgrade as the API gives it: %d %s", a.status, a.text)
	}
	s.splRunClean(t, "src_a", "identity_conflict", "source_conflict")
	a = s.splCall(t, http.MethodGet, "/v1/sync-runs/R-"+upbRunDigits(upbText(t, s, `SELECT max(run_no)::text FROM sync_run`)), "", "")
	data, _ := irwAt(a.doc, "data").(map[string]any)
	if summary, has := data["upgrade"]; a.status != http.StatusOK || !has || summary != nil {
		t.Errorf("a run after the upgrade: %d %s", a.status, a.text)
	}
}

// upbRunDigits are the digits of the id of a run.
func upbRunDigits(number string) string {
	for len(number) < 6 {
		number = "0" + number
	}
	return number
}
