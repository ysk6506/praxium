package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The rest of the expectations (REQ-170): the other kinds of a dataset and the expectations of a feed. Every helper here starts with exk.

// exkServers has two servers with no rack, two that repeat a serial, one rack that is not in the racks file and a power state that is no word.
const exkServers = "asset_id,serial_no,manufacturer,rack_asset_id,power_state\n" +
	"S1,SN-1,acme,RK1,on\nS2,SN-1,acme,RK2,off\nS3,SN-3,acme,RK9,on\nS4,SN-4,acme,,on\nS5,SN-5,acme,RK1,unknown\n"

const exkRacks = "asset_id,rack_name,total_u\nRK1,north,42\nRK2,west,abc\nRK3,south,\nRK4,east,99\n"

// exkSource is the ledger source with the expectations put in a dataset (racks or servers).
func exkSource(dataset, expectations string) string {
	cols := map[string]string{
		"ds_racks":   `"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"total_u"}]}`,
		"ds_servers": `"columns":[{"name":"asset_id"},{"name":"serial","paths":["serial_number","serial_no"]},{"name":"manufacturer"},{"name":"rack_asset_id"},{"name":"power_state"}]}`,
	}
	return strings.Replace(sourceJSON, cols[dataset], strings.TrimSuffix(cols[dataset], "}")+`,"expectations":`+expectations+`}`, 1)
}

// exkRun receives the racks and the servers of the rig with the expectations, a page of two rows at a time, with the spools in a memory that is looked at after.
func exkRun(t *testing.T, source, mapping string) (IntakeReport, error, *MemorySpools) {
	t.Helper()
	spools := &MemorySpools{}
	plan := sxScalePlan(t, source, mapping)
	rep, err := Intake{Reader: sxTexts{"ds_racks": exkRacks, "ds_servers": exkServers, "ds_vms": vmsV1}, Sink: &sxMemory{}, Plan: plan, Options: PageOptions{MaxRows: 2},
		Spool: spools.Files(), SpoolRows: 2}.Run(context.Background())
	return rep, err, spools
}

func exkLine(rep IntakeReport, dataset string) DatasetIntake {
	for _, l := range rep.Datasets {
		if l.Dataset == dataset {
			return l
		}
	}
	return DatasetIntake{}
}

// [REQ-170]
// The rest of the kinds of a dataset count their violations: the records over a maximum, the values out of a range or of a value type, the records that repeat a
// value (read from a spool, so that nothing grows with the rows), and the columns of a shape that a file lacks.
func TestExkTheOtherKindsOfADatasetCountTheirViolations(t *testing.T) {
	rep, err, spools := exkRun(t, exkSource("ds_racks", `[{"kind":"max_records","max":3},{"kind":"in_range","column":"total_u","from":1,"to":50},{"kind":"matches_value_type","column":"total_u","value_type":"integer"},`+
		`{"kind":"unique","column":"rack_name"},{"kind":"shape","values":["asset_id","rack_name"]}]`), mappingJSON)
	if err != nil {
		t.Fatal(err)
	}
	got := exkLine(rep, "ds_racks").Problems
	// 4 records are 1 over 3; abc and 99 are out of 1..50; abc is no integer; the four rack names are different; no column of the shape is lacking
	if got["expectation_max_records"] != 1 || got["expectation_in_range"] != 2 || got["expectation_matches_value_type"] != 1 || got["expectation_unique"] != 0 || got["expectation_shape"] != 0 {
		t.Errorf("the problems of the racks: %+v", got)
	}
	if spools.Left() != 0 {
		t.Errorf("%d pieces of the spools are left", spools.Left())
	}
	rep, err, spools = exkRun(t, exkSource("ds_servers", `[{"kind":"unique","column":"serial"},{"kind":"unique","column":"manufacturer","on_violation":"warn"}]`), mappingJSON)
	if err != nil {
		t.Fatal(err)
	}
	// SN-1 twice is one violation; acme five times is four
	if got := exkLine(rep, "ds_servers").Problems; got["expectation_unique"] != 5 {
		t.Errorf("the problems of the servers: %+v", got)
	}
	if spools.Left() != 0 {
		t.Errorf("%d pieces of the spools are left", spools.Left())
	}
}

// [REQ-170]
// A references expectation is judged when both datasets are in, whichever comes first: the values of the column that the other dataset does not have are the
// violations, and when that dataset was not received whole nothing can be said and the problem says so.
func TestExkAReferenceIsJudgedWhenBothDatasetsAreIn(t *testing.T) {
	refs := `[{"kind":"references","column":"rack_asset_id","references":{"dataset":"ds_racks","column":"asset_id"}}]`
	rep, err, spools := exkRun(t, exkSource("ds_servers", refs), mappingJSON)
	if err != nil {
		t.Fatal(err)
	}
	// RK9 is in no rack; the server with no rack has no value to judge
	if got := exkLine(rep, "ds_servers").Problems; got["expectation_references"] != 1 {
		t.Errorf("the problems of the servers: %+v", got)
	}
	if spools.Left() != 0 {
		t.Errorf("%d pieces of the spools are left", spools.Left())
	}
	// the racks refer to the servers: the dataset they refer to comes after them
	back := `[{"kind":"references","column":"asset_id","references":{"dataset":"ds_servers","column":"rack_asset_id"}}]`
	rep, err, _ = exkRun(t, exkSource("ds_racks", back), mappingJSON)
	if err != nil {
		t.Fatal(err)
	}
	if got := exkLine(rep, "ds_racks").Problems; got["expectation_references"] != 2 {
		t.Errorf("the problems of the racks: %+v", got) // RK3 and RK4 are in no server's rack
	}
	failing := strings.Replace(refs, `"references":{`, `"on_violation":"fail","references":{`, 1)
	_, err, _ = exkRun(t, exkSource("ds_servers", failing), mappingJSON)
	var broken *ExpectationError
	if !errors.As(err, &broken) || broken.Dataset != "ds_servers" || broken.Kind != ExpectReferences || broken.Violations != 1 {
		t.Errorf("a failing reference: %v", err)
	}
	// a dataset that the reader does not give this time is not received: the reference cannot be judged
	plan := sxScalePlan(t, exkSource("ds_servers", refs), mappingJSON)
	rep, err = Intake{Reader: sxTexts{"ds_servers": exkServers, "ds_vms": vmsV1}, Sink: &sxMemory{}, Plan: plan}.Run(context.Background())
	if err != nil || exkLine(rep, "ds_servers").Problems[ProblemExpectationUnjudged] != 1 {
		t.Errorf("a reference to a dataset that was not received: %v %+v", err, rep)
	}
}

// [REQ-170]
// The definition says what is wrong with the new kinds at the field, and the compilation what the model and the source have not: a value type that is none, a
// dataset that is not there or a column it does not declare.
func TestExkTheNewKindsAreCheckedAtTheirFields(t *testing.T) {
	for name, bad := range map[string]string{
		"in_range without a bound":   `[{"kind":"in_range","column":"total_u"}]`,
		"in_range upside down":       `[{"kind":"in_range","column":"total_u","from":9,"to":1}]`,
		"max_records without a max":  `[{"kind":"max_records"}]`,
		"max_records with a minimum": `[{"kind":"max_records","max":2,"min":1}]`,
		"value type without a name":  `[{"kind":"matches_value_type","column":"total_u"}]`,
		"unique with values":         `[{"kind":"unique","column":"total_u","values":["1"]}]`,
		"references without a place": `[{"kind":"references","column":"total_u"}]`,
		"shape without columns":      `[{"kind":"shape"}]`,
		"shape with a column":        `[{"kind":"shape","values":["a"],"column":"total_u"}]`,
	} {
		if _, err := ParseSource(strings.NewReader(exkSource("ds_racks", bad))); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	for name, bad := range map[string]string{
		"a value type that is none": `[{"kind":"matches_value_type","column":"total_u","value_type":"nothing"}]`,
		"a dataset that is none":    `[{"kind":"references","column":"total_u","references":{"dataset":"ds_none","column":"x"}}]`,
		"a column that is none":     `[{"kind":"references","column":"total_u","references":{"dataset":"ds_servers","column":"x"}}]`,
	} {
		if _, err := sxCompile(t, exkSource("ds_racks", bad), mappingJSON, true); err == nil {
			t.Errorf("%s was accepted by the compilation", name)
		}
	}
}

// exkMapping is the mapping of the rig with expectations in its feed of racks.
func exkMapping(expectations string) string {
	return strings.Replace(mappingJSON, `{"id":"f_rack","dataset":"ds_racks",`, `{"id":"f_rack","dataset":"ds_racks","expectations":`+expectations+`,`, 1)
}

// [REQ-170]
// The expectations of a feed judge the rows the feed reads: a warning is counted in the problems of the dataset, a failing one ends the receiving with the feed
// named, the rows a rule filtered out are not judged, and a feed over a refinement judges the rows the refinement made.
func TestExkTheExpectationsOfAFeedJudgeTheRowsTheFeedReads(t *testing.T) {
	rep, err, _ := exkRun(t, sourceJSON, exkMapping(`[{"kind":"not_empty","column":"total_u"},{"kind":"max_records","max":3},{"kind":"unique","column":"rack_name"}]`))
	if err != nil {
		t.Fatal(err)
	}
	// RK3 has no total_u; four rows are one over three
	if got := exkLine(rep, "ds_racks").Problems; got["expectation_not_empty"] != 1 || got["expectation_max_records"] != 1 || got["expectation_unique"] != 0 {
		t.Errorf("the problems of the racks: %+v", got)
	}
	_, err, _ = exkRun(t, sourceJSON, exkMapping(`[{"kind":"not_empty","column":"total_u","on_violation":"fail"}]`))
	var broken *ExpectationError
	if !errors.As(err, &broken) || broken.Feed != "f_rack" || broken.Dataset != "ds_racks" || broken.Violations != 1 {
		t.Fatalf("a failing expectation of a feed: %v", err)
	}
	if r := broken.Reason(); r.Feed != "f_rack" || r.Expectation != ExpectNotEmpty || !r.Stop {
		t.Errorf("the reason: %+v", r)
	}
	// a filter takes out the rack with no total_u: the feed does not read it, so the expectation of the feed has nothing to find
	filtered := strings.Replace(exkMapping(`[{"kind":"not_empty","column":"total_u","on_violation":"fail"}]`), `{"feeds":[`,
		`{"refinements":[{"id":"r_racks","input":"ds_racks","ops":[{"op":"filter","column":"total_u","not_empty":true}]}],"feeds":[`, 1)
	filtered = strings.Replace(filtered, `"dataset":"ds_racks"`, `"dataset":"r_racks"`, 1)
	if rep, err, _ = exkRun(t, sourceJSON, filtered); err != nil {
		t.Fatalf("the rows a filter took out are judged: %v", err)
	}
	if got := exkLine(rep, "ds_racks"); got.Records != 4 || got.Problems["expectation_not_empty"] != 0 {
		t.Errorf("the racks: %+v", got)
	}
	// a feed cannot have a shape expectation, and its column is a column of the rows it reads
	for name, bad := range map[string]string{"a shape": `[{"kind":"shape","values":["asset_id"]}]`, "a column the feed does not read": `[{"kind":"not_empty","column":"zz"}]`} {
		if _, err := sxCompile(t, sourceJSON, exkMapping(bad), true); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// [REQ-170]
// A unique expectation writes its values to the spool of the run, and the bytes count against the stage limit like those of the staged pages, so that a source whose
// values do not fit is stopped and not the memory of the server.
func TestExkTheValuesOfAUniqueExpectationAreKeptInTheSpoolAndCountedAgainstTheLimit(t *testing.T) {
	var b strings.Builder
	b.WriteString("asset_id,rack_name,total_u\n")
	for i := 0; i < 400; i++ {
		b.WriteString("RK" + strings.Repeat("x", i%7) + string(rune('A'+i%26)) + string(rune('a'+i/26)) + ",name,42\n")
	}
	source := strings.Replace(exkSource("ds_racks", `[{"kind":"unique","column":"asset_id"}]`), `"adapter":"file",`, `"adapter":"file","limits":{"max_stage_bytes":1},`, 1)
	spools := &MemorySpools{}
	_, err := Intake{Reader: sxTexts{"ds_racks": b.String()}, Sink: &sxMemory{}, Plan: sxScalePlan(t, source, mappingJSON), Options: PageOptions{MaxRows: 50},
		Spool: spools.Files(), SpoolRows: 10}.Run(context.Background())
	var over *StageLimitError
	if !errors.As(err, &over) {
		t.Fatalf("the receiving ended with %v", err)
	}
	if spools.Left() != 0 {
		t.Errorf("%d pieces are left", spools.Left())
	}
}
