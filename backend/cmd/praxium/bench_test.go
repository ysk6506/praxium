package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-134] [REQ-618] [REQ-633] praxium bench ingest builds a synthetic source, reads it three ways and says what it measured, in what
// conditions, and nothing that it did not measure: the first run reads everything, the run after a change reads only what changed (the
// cursor of the incremental dataset), and the run that reads everything again finds nothing new. The numbers are not checked, as they are
// those of a machine; what is checked is what each run read and found.
func TestBenchIngestMeasuresThreeRunsAndSaysTheirConditions(t *testing.T) {
	r := irpNew(t)
	code, out, errOut := r.irpExec("bench", "ingest", "-store-dsn-file", r.dsn, "-objects", "2000", "-changed-percent", "5", "-estimate-objects", "30000000", "-json")
	if code != exitOK {
		t.Fatalf("bench: %d %s\n%s", code, errOut, out)
	}
	var res benchResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out)
	}
	c := res.Conditions
	if c.Objects != 2000 || c.Racks+c.Servers != 2000 || c.CPUs < 1 || c.Go == "" || c.Server == "" || len(c.ServerSet) == 0 || len(c.NotMeasured) == 0 {
		t.Fatalf("conditions: %+v", c)
	}
	if len(res.Runs) != 3 {
		t.Fatalf("runs: %+v", res.Runs)
	}
	first, inc, again := res.Runs[0], res.Runs[1], res.Runs[2]
	if first.Records != 2000 || first.NewObjects != 2000 || first.PeakHeapMiB <= 0 {
		t.Fatalf("first run: %+v", first)
	}
	changed := (c.Servers + 19) / 20
	if inc.Read != "since" || inc.Records != changed+c.Racks || inc.NewObjects != 0 || inc.DiffRows != changed {
		t.Fatalf("run after a change (%d servers changed): %+v", changed, inc)
	}
	if again.Read != "full" || again.NewObjects != 0 || again.Records < 2000 {
		t.Fatalf("run that reads everything: %+v", again)
	}
	if len(res.Estimates) != 1 || res.Estimates[0].Basis != "estimate" || res.Estimates[0].Objects != 30_000_000 {
		t.Fatalf("estimates: %+v", res.Estimates)
	}
	// a database that has runs is refused
	if code, _, errOut = r.irpExec("bench", "ingest", "-store-dsn-file", r.dsn, "-objects", "200"); code != exitFailure || !strings.Contains(errOut, "has runs already") {
		t.Fatalf("a used database: %d %s", code, errOut)
	}
}

func TestBenchIngestRefusesWhatItCannotMeasure(t *testing.T) {
	d, _, stop := apiDeps(nil, nil)
	defer stop()
	for _, args := range [][]string{{"bench"}, {"bench", "ingest"}, {"bench", "ingest", "-store-dsn-file", "x", "-objects", "5"},
		{"bench", "ingest", "-store-dsn-file", "x", "-changed-percent", "0"}, {"bench", "ingest", "-store-dsn-file", "x", "extra"}} {
		var out, errOut strings.Builder
		if code := execute(args, &out, &errOut, d); code == exitOK {
			t.Errorf("%v: accepted", args)
		}
	}
}
