package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The walk-through of the guide to the ingestion definitions (7): a map that lacks a state, then the map mended and the same file run again
// (ADR-0146). Every helper starts with rck, so that none meets a name of another test file of this folder.

const rckGuideSource = `{"id":"src_my_servers","adapter":"file","datasets":[{"id":"ds_servers","parser":"csv","natural_key":["asset_no"],
 "ignore_rows_without_key":true,"columns":[{"name":"asset_no","paths":["관리번호"]},{"name":"name","paths":["서버명"]},
 {"name":"manufacturer","paths":["제조사"]},{"name":"serial","paths":["시리얼"]},{"name":"status","paths":["상태"]},
 {"name":"bmc_mac","paths":["BMC MAC"]},{"name":"rack","paths":["랙"]}]}]}`

// rckGuideMapping is the mapping of the walk-through with the map of the states given.
func rckGuideMapping(states string) string {
	return `{"refinements":[{"id":"rf_servers","input":"ds_servers","ops":[{"op":"replace","column":"status","function":"map","map":{` + states + `}}]}],
"feeds":[{"id":"f_server","dataset":"rf_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
 "attributes":[{"attribute":"name","column":"name"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"serial_number","column":"serial"},
  {"attribute":"power_state","column":"status"}],
 "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}]}],
 "identifiers":[{"scheme":"bmc_mac","column":"bmc_mac"}]}]}`
}

const rckGuideServers = "관리번호,서버명,제조사,시리얼,상태,BMC MAC,랙\nS-0001,web-01,Zorvane,SN-A100,운영,02:00:5e:00:00:01,R-01\n" +
	"S-0002,web-02,Zorvane,SN-A200,유휴,02:00:5e:00:00:02,R-01\nS-0003,db-01,Kelmar,SN-B100,운영,02:00:5e:00:00:03,R-02\n" +
	"S-0004,db-02,Kelmar,SN-B200,점검,02:00:5e:00:00:04,R-02\n,합계 4대,,,,,\n"

// rckGuideRun runs the walk-through's command with the map of the states given and gives the code and the output.
func rckGuideRun(t *testing.T, r *irpRig, dir, states string) (int, string) {
	t.Helper()
	mapping := filepath.Join(dir, "mapping.json")
	if err := os.WriteFile(mapping, []byte(rckGuideMapping(states)), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := r.irpExec("ingest", "run", "-store-dsn-file", r.dsn, "-source", filepath.Join(dir, "source.json"), "-mapping", mapping,
		"-input", "ds_servers="+filepath.Join(dir, "servers.csv"))
	if errOut != "" {
		t.Errorf("the run said on the error output: %s", errOut)
	}
	return code, out
}

// [REQ-998] [REQ-984]
func TestRckTheWalkThroughOfTheGuideMendsTheMapAndTheNextRunShowsNoProblemLeft(t *testing.T) {
	r := irpNew(t)
	dir := t.TempDir()
	for name, text := range map[string]string{"source.json": rckGuideSource, "servers.csv": rckGuideServers} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	line := `problem invalid_value dataset=ds_servers key=S-0004 field=status: attribute power_state: "점검" is none of the values`
	code, out := rckGuideRun(t, r, dir, `"운영":"on","유휴":"off"`)
	if code != exitOK {
		t.Fatalf("the first run ended %d:\n%s", code, out)
	}
	irpHas(t, "the first run", out, "problems invalid_value=1", line, `completed with 1 problem (see "problem" lines above)`)
	// the map mended: the records are as they were, the state of db-02 is known, and no problem of the former map is left
	code, out = rckGuideRun(t, r, dir, `"운영":"on","유휴":"off","점검":"unknown"`)
	if code != exitOK {
		t.Fatalf("the run with the map mended ended %d:\n%s", code, out)
	}
	irpHas(t, "the run with the map mended", out, "unchanged=4", "completed without problems")
	if strings.Contains(out, "problem ") || strings.Contains(out, "problems ") {
		t.Errorf("the run with the map mended shows a problem:\n%s", out)
	}
}
