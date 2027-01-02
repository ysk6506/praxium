package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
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
	if a.status != http.StatusOK || irwAt(a.doc, "data", "upgrade", "merged") != float64(2) || irwAt(a.doc, "data", "upgrade", "split") != float64(2) || irwAt(a.doc, "data", "upgrade", "children") != float64(1) {
		t.Errorf("the summary of the upgrade as the API gives it: %d %s", a.status, a.text)
	}
	s.splRunClean(t, "src_a", "identity_conflict", "source_conflict")
	a = s.splCall(t, http.MethodGet, "/v1/sync-runs/R-"+upbRunDigits(upbText(t, s, `SELECT max(run_no)::text FROM sync_run`)), "", "")
	data, _ := irwAt(a.doc, "data").(map[string]any)
	if summary, has := data["upgrade"]; a.status != http.StatusOK || !has || summary != nil {
		t.Errorf("a run after the upgrade: %d %s", a.status, a.text)
	}
}

// upbSplitRig is a beta.3 database that holds one object for two records, b-6 and b-7, that give two serial numbers: a weak key the mapping no longer has joined
// them. Each of the two has a weak key of its own before and after. one is the id of the object.
func upbSplitRig(t *testing.T) (s *splServer, one string) {
	t.Helper()
	const own = `,{"scheme":"redfish_system_id","column":"asset_id","priority":3}`
	s = upbRigWith(t, own+`,{"scheme":"bmc_mac","column":"host","priority":4}`)
	shared := func(asset, serial, ip string) string {
		return fmt.Sprintf(`{"asset_id":%q,"uuid":"","ip":%q,"host":"02:00:5e:10:00:66","mfr":"Acme","serial":%q}`, asset, ip, serial)
	}
	upbBeta3With(t, s, own, func() {
		s.b.set("/servers", upbServerB("b-1", "uuid-1", "192.0.2.10", "SN-1"), upbServerB("b-2", "uuid-2", "192.0.2.21", "SN-3"), upbServerB("b-5", "uuid-5", "192.0.2.40", "SN-4"),
			upbServerB("b-4", "uuid-2", "192.0.2.22", "SN-2"), shared("b-6", "SN-6", "192.0.2.60"), shared("b-7", "SN-7", "192.0.2.61"))
		s.splRun(t, "src_b")
	})
	before := upbNames(t, s.dsn)
	if (before["b-6"] == "") == (before["b-7"] == "") {
		t.Fatalf("the database of beta.3 has one object for b-6 and b-7: %v", before)
	}
	return s, before["b-6"] + before["b-7"]
}

// upbSplitSummary holds that the API of the server that is running says the upgrade split one object, and that one of b-6 and b-7 kept it.
func upbSplitSummary(t *testing.T, s *splServer, one string) {
	t.Helper()
	run := upbText(t, s, `SELECT run_no::text FROM sync_run WHERE jsonb_path_exists(counts, '$.**.upgrade ? (@.merged >= 0)')`)
	a := s.splCall(t, http.MethodGet, "/v1/sync-runs/R-"+upbRunDigits(run), "", "")
	if a.status != http.StatusOK || irwAt(a.doc, "data", "upgrade", "merged") != float64(2) || irwAt(a.doc, "data", "upgrade", "split") != float64(1) || irwAt(a.doc, "data", "upgrade", "children") != float64(1) {
		t.Errorf("the summary of the upgrade as the API gives it: %d %s", a.status, a.text)
	}
	got := s.splServers(t)
	if got["b-6"] == "" || got["b-7"] == "" || got["b-6"] == got["b-7"] || (got["b-6"] != one && got["b-7"] != one) {
		t.Errorf("b-6 and b-7 are two servers, one of them %s: %v", one, got)
	}
}

// [REQ-2058] [REQ-2063]
// An upgrade that splits an object counts the split in its summary: in the API, in the log of the server that computes it, and on the line of the command when the
// first run after the upgrade is one of the command.
func TestUpbTheSummaryOfTheUpgradeCountsWhatItSplit(t *testing.T) {
	t.Run("the server", func(t *testing.T) {
		s, one := upbSplitRig(t)
		upbUpgrade(t, s)
		splWait(t, "the log says what the upgrade did", nil, func() bool {
			return strings.Contains(s.errs(), `"msg":"praxium computed a KG anew after the upgrade"`)
		})
		if log := s.errs(); !strings.Contains(log, `"objects_merged":2,"objects_split":1,"children_merged":1`) {
			t.Errorf("the log of the server: %s", log)
		}
		upbSplitSummary(t, s, one)
	})
	t.Run("the command", func(t *testing.T) {
		s, one := upbSplitRig(t)
		r, dir := irpNew(t), t.TempDir()
		code, out, errOut := r.irpExec("ingest", "run", "-store-dsn-file", s.args[slices.Index(s.args, "-store-dsn-file")+1], "-data-dir", s.r.e.dataDir, "-accept", "first_apply,definitions_changed",
			"-source", putFile(t, dir, "source.json", []byte(fmt.Sprintf(splSourceA, "http://"+s.a.hostPort()+"/v1"))), "-mapping", putFile(t, dir, "mapping.json", []byte(impMapping("src_a", splFeedA))),
			"-credential", "sec_a.token="+putFile(t, dir, "token", []byte(srkTok1)))
		if code != exitOK || !strings.Contains(out, "\n  upgrade objects_merged=2 objects_split=1 children_merged=1\n") {
			t.Fatalf("the run of the upgrade: %d %s\n%s", code, errOut, out)
		}
		s.irwServer, s.clock = splServe(t, s.args...)
		upbSplitSummary(t, s, one)
	})
}

// upbRunDigits are the digits of the id of a run.
func upbRunDigits(number string) string {
	for len(number) < 6 {
		number = "0" + number
	}
	return number
}
