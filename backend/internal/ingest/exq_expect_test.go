package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The expectations of a dataset (REQ-170). Every helper here starts with exq.

// exqSource is the ledger source with the expectations put in its dataset of racks.
func exqSource(expectations string) string {
	return strings.Replace(sourceJSON, `"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"total_u"}]}`,
		`"columns":[{"name":"asset_id"},{"name":"rack_name"},{"name":"total_u"}],"expectations":`+expectations+`}`, 1)
}

const exqRacks = "asset_id,rack_name,total_u\nRK1,north,42\nRK2,,42\nRK3,south,\nRK4,east,99\n"

// [REQ-170]
// The definition says what is wrong with an expectation, at the field: a kind that is none of the three, a column the dataset does not
// declare, values that are missing, a minimum that is no number from 1, and more expectations than a dataset may have.
func TestExqTheDefinitionOfAnExpectationIsCheckedAtItsField(t *testing.T) {
	good := `[{"kind":"not_empty","column":"rack_name"},{"kind":"one_of","column":"total_u","values":["42","48"],"on_violation":"fail"},{"kind":"min_records","min":2,"on_violation":"warn"}]`
	if _, err := ParseSource(strings.NewReader(exqSource(good))); err != nil {
		t.Fatalf("good expectations: %v", err)
	}
	for name, bad := range map[string]string{
		"a kind that is none":           `[{"kind":"regex","column":"rack_name"}]`,
		"a column that is not there":    `[{"kind":"not_empty","column":"colour"}]`,
		"one_of without values":         `[{"kind":"one_of","column":"rack_name"}]`,
		"not_empty with values":         `[{"kind":"not_empty","column":"rack_name","values":["a"]}]`,
		"min_records without a minimum": `[{"kind":"min_records"}]`,
		"min_records with a column":     `[{"kind":"min_records","min":1,"column":"rack_name"}]`,
		"a violation that is no word":   `[{"kind":"not_empty","column":"rack_name","on_violation":"stop"}]`,
		"too many":                      "[" + strings.Repeat(`{"kind":"not_empty","column":"rack_name"},`, MaxExpectations) + `{"kind":"not_empty","column":"rack_name"}]`,
	} {
		if _, err := ParseSource(strings.NewReader(exqSource(bad))); err == nil {
			t.Errorf("%s was accepted", name)
		} else if de, ok := DefinitionErrorsOf(err); !ok || !strings.Contains(de.Error(), "expectation ") {
			t.Errorf("%s: the error does not name the field: %v", name, err)
		}
	}
	// a change of the expectations is a change of the mapping, not of the connection
	before, _ := ParseSource(strings.NewReader(sourceJSON))
	after, _ := ParseSource(strings.NewReader(exqSource(good)))
	if got := ClassifyChange(before, after); got.Kind == ChangeConnection {
		t.Errorf("a change of the expectations is a change of the connection: %+v", got)
	}
}

// [REQ-170]
// A warning expectation counts its violations in the problems of the dataset and lets the receiving go on to the end; the counts are of
// the records, and nothing of a value is in them.
func TestExqAWarningCountsItsViolationsAndTheReceivingGoesOn(t *testing.T) {
	plan := sxScalePlan(t, exqSource(`[{"kind":"not_empty","column":"rack_name"},{"kind":"one_of","column":"total_u","values":["42","48"]},{"kind":"min_records","min":10}]`), mappingJSON)
	mem := &sxMemory{}
	rep, err := Intake{Reader: sxTexts{"ds_racks": exqRacks}, Sink: mem, Plan: plan, Options: PageOptions{MaxRows: 2}}.Run(context.Background())
	if err != nil || len(rep.Datasets) != 1 {
		t.Fatalf("the receiving: %v %+v", err, rep)
	}
	got := rep.Datasets[0]
	// RK2 has no rack_name; RK4 has a total_u that is none of the two (RK3 has none, which not_empty of its own column does not judge); 4 records are 6 short of 10
	if got.Problems["expectation_not_empty"] != 1 || got.Problems["expectation_one_of"] != 1 || got.Problems["expectation_min_records"] != 6 || !got.Complete || got.Records != 4 {
		t.Errorf("the problems of the dataset: %+v", got)
	}
	for kind := range got.Problems {
		if strings.Contains(kind, "north") || strings.Contains(kind, "RK") {
			t.Errorf("a value is in the kind %q", kind)
		}
	}
}

// [REQ-170]
// A failing expectation stops the receiving of the dataset when it is over, with an error that names the dataset, the kind and how many
// records violated it, and whose reason always stops and cannot be accepted; the same data without the violation is received whole.
func TestExqAFailingExpectationStopsTheRunAndItsReasonCannotBeAccepted(t *testing.T) {
	plan := sxScalePlan(t, exqSource(`[{"kind":"not_empty","column":"rack_name","on_violation":"fail"}]`), mappingJSON)
	_, err := Intake{Reader: sxTexts{"ds_racks": exqRacks}, Sink: &sxMemory{}, Plan: plan, Options: PageOptions{MaxRows: 2}}.Run(context.Background())
	var broken *ExpectationError
	if !errors.As(err, &broken) || broken.Dataset != "ds_racks" || broken.Kind != ExpectNotEmpty || broken.Violations != 1 {
		t.Fatalf("the receiving ended with %v", err)
	}
	if r := broken.Reason(); r.Code != GuardExpectation || !r.Stop || r.Dataset != "ds_racks" || r.Expectation != ExpectNotEmpty || r.Violations != 1 {
		t.Errorf("the reason: %+v", r)
	}
	for _, code := range GuardCodes() {
		if code == GuardExpectation {
			t.Error("the reason can be accepted")
		}
	}
	clean := "asset_id,rack_name,total_u\nRK1,north,42\nRK2,west,42\n"
	rep, err := Intake{Reader: sxTexts{"ds_racks": clean}, Sink: &sxMemory{}, Plan: plan, Options: PageOptions{MaxRows: 2}}.Run(context.Background())
	if err != nil || len(rep.Datasets) != 1 || !rep.Datasets[0].Complete || len(rep.Datasets[0].Problems) != 0 {
		t.Errorf("data that holds the expectation: %v %+v", err, rep)
	}
}

// exqFailStore is a store whose receiving ends with a failing expectation.
type exqFailStore struct{ *flwFake }

func (exqFailStore) Receive(context.Context, RunLease, Intake) (IntakeReport, error) {
	return IntakeReport{}, &ExpectationError{Dataset: "ds_racks", Kind: ExpectMinRecords, Violations: 3}
}

// [REQ-170]
// The runner ends a run whose receiving ended with a failing expectation as canceled with the guard stop and the reason in its verdict,
// and advances nothing.
func TestExqTheRunnerEndsARunThatAnExpectationFailedAsCanceledWithItsReason(t *testing.T) {
	k := flwKitOf(t)
	k.flow.Store = exqFailStore{k.f}
	res, err := flwGo(k, context.Background(), nil)
	if err != nil || res.End.Stage != RunCanceled || res.End.Code != string(CodeGuardStop) || k.f.flwCalls("Advance:") != "" {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	if reasons := GuardReasonsOf([]byte(res.End.Verdict)); len(reasons) != 1 || reasons[0].Code != GuardExpectation || reasons[0].Violations != 3 || reasons[0].Expectation != ExpectMinRecords || !reasons[0].Stop {
		t.Errorf("the verdict: %q", res.End.Verdict)
	}
}
