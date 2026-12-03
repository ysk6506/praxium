package main

import (
	"bytes"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// What the commands tell of the order of the sources (ADR-0154): the ties of the ranks a definition set has when it is put in, and the
// reasons of the safeguards that did not stop a run. Every helper here starts with cfv; they declare no method. The definitions are made up.

// cfvRanked is the made-up source of impSource with a rank.
func cfvRanked(id, dataset string, rank int) string {
	return strings.Replace(impSource(id, dataset), `"adapter":"file"`, `"rank":`+strconv.Itoa(rank)+`,"adapter":"file"`, 1)
}

// [REQ-775]
func TestCfvImportWarnsOfTwoSourcesThatGiveAnAttributeWithTheSameRanksAndStoresThemStill(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	if code, out, errOut := impImport(t, d, dir, cfvRanked("src_b", "ds_b", 0), impMapping("m_b", impFeed("f_b", "ds_b"))); code != exitOK || strings.Contains(out, "warning: the sources") {
		t.Fatalf("one source: %d %s%s", code, out, errOut)
	}
	code, out, errOut := impImport(t, d, dir, cfvRanked("src_a", "ds_a", 0), impMapping("m_a", impFeed("f_a", "ds_a")))
	if code != exitOK || !strings.Contains(out, "stored D-2") {
		t.Fatalf("the second source: %d %s%s", code, out, errOut)
	}
	var warned []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "warning: the sources ") {
			warned = append(warned, l)
		}
	}
	// the feeds give name, manufacturer and serial_number: a line each, in the order of the attribute, src_a first by its id
	if len(warned) != 3 || !strings.Contains(warned[0], "src_a and src_b both give PhysicalServer.manufacturer with the rank 0 of the attribute and the rank 0 of the source") ||
		!strings.Contains(warned[0], "(src_a first)") || !strings.Contains(warned[1], "PhysicalServer.name") || !strings.Contains(warned[2], "PhysicalServer.serial_number") {
		t.Fatalf("the warnings:\n%s", strings.Join(warned, "\n"))
	}
	// the same files again change nothing and still warn; another rank of the source ends the ties
	if code, out, _ := impImport(t, d, dir, cfvRanked("src_a", "ds_a", 0), impMapping("m_a", impFeed("f_a", "ds_a"))); code != exitOK ||
		!strings.Contains(out, "nothing changed") || strings.Count(out, "warning: the sources ") != 3 {
		t.Errorf("the same files again: %d %s", code, out)
	}
	if code, out, errOut := impImport(t, d, dir, cfvRanked("src_a", "ds_a", 1), impMapping("m_a", impFeed("f_a", "ds_a"))); code != exitOK ||
		strings.Contains(out, "warning: the sources ") {
		t.Errorf("another rank: %d %s%s", code, out, errOut)
	}
}

// [REQ-994]
func TestCfvTheOutputOfARunSaysWhatAReasonThatDidNotStopItDid(t *testing.T) {
	var out bytes.Buffer
	res := ingest.FlowResult{End: ingest.RunEnd{Stage: ingest.RunSucceeded}, Report: ingest.RunReportOf(ingest.RunTotals{}, nil),
		Guard: []ingest.GuardReason{{Code: ingest.GuardRulesChanged}, {Code: ingest.GuardDefinitionsChanged}, {Code: ingest.GuardFirstApply},
			{Code: ingest.GuardIncomplete, Datasets: 2, LeftOut: 1}, {Code: ingest.GuardMassLoss, Type: "Rack", Closed: 9, Live: 10}, {Code: "later_reason"}}}
	printRun(&out, cliShown{no: 4, source: "src_a", kg: "main", res: res})
	text := out.String()
	for _, want := range []string{
		"  guard computation_rules_changed stop=false\n  note: computation_rules_changed did not stop the run: the rules for choosing between the values",
		"  guard definitions_changed stop=false\n  note: definitions_changed did not stop the run: the definitions changed since the source applied last, so it computed the whole KG again",
		"  note: first_apply did not stop the run: the source applied no definitions before, so it computed the whole KG",
		"  guard incomplete stop=false datasets=2 left_out=1 seen_only=0\n  note: incomplete did not stop the run:",
		"  guard mass_loss stop=false type=Rack closed=9 live=10\n  note: mass_loss did not stop the run:",
		"  note: later_reason did not stop the run: it went on with it",
		"multi_source_attributes=0 decided_by_source_id=0",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the output has no %q:\n%s", want, text)
		}
	}
	// a reason that stopped the run has no note
	out.Reset()
	res.End = ingest.RunEnd{Stage: ingest.RunCanceled, Code: string(ingest.CodeGuardStop)}
	res.Guard = []ingest.GuardReason{{Code: ingest.GuardMassLoss, Type: "Rack", Closed: 9, Live: 10, Stop: true}}
	printRun(&out, cliShown{no: 5, source: "src_a", kg: "main", res: res})
	if !strings.Contains(out.String(), "guard mass_loss stop=true") || strings.Contains(out.String(), "note: mass_loss") {
		t.Errorf("a reason that stopped the run:\n%s", out.String())
	}
	out.Reset()
	printRunJSON(&out, cliShown{no: 5, source: "src_a", kg: "main", res: res})
	if !strings.Contains(out.String(), `"guard":[{"code":"mass_loss","type":"Rack","closed":9,"live":10,"stop":true}]`) {
		t.Errorf("the reasons with -json: %s", out.String())
	}
}
