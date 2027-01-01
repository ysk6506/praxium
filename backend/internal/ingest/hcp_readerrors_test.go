package ingest

import (
	"fmt"
	"strings"
	"testing"
)

// hcpErrSource is a source of one read of two steps, read by three datasets, and one dataset with steps of its own; the steps are given.
func hcpErrSource(readSteps, ownSteps string) string {
	ds := func(id string) string {
		return fmt.Sprintf(`{"id":%q,"read":"rd_a","step":"b","natural_key":["id"],"columns":[{"name":"id"}]}`, id)
	}
	return `{"version":1,"id":"src_a","adapter":"http","connection":{"base_url":"https://api.example.test/v1","auth":{"kind":"none"}},
	"reads":[{"id":"rd_a","steps":` + readSteps + `}],
	"datasets":[` + ds("ds_one") + `,` + ds("ds_two") + `,` + ds("ds_three") + `,
	{"id":"ds_own","steps":` + ownSteps + `,"natural_key":["id"],"columns":[{"name":"id"}]}]}`
}

const (
	hcpGoodSteps = `[{"id":"a","request":{"path":"/a"},"items":"items"},{"id":"b","from":{"values":{"x":"id"}},"request":{"path":"/b/{from.x}"},"items":"items"}]`
	hcpBadFrom   = `[{"id":"a","request":{"path":"/a"},"items":"items"},{"id":"b","from":{"values":{"x":"id"},"transform":{"y":["trim"]}},"request":{"path":"/b/{from.x}"},"items":"items"}]`
	hcpPostSteps = `[{"id":"a","request":{"path":"/a"},"items":"items"},{"id":"b","from":{"values":{"x":"id"}},"request":{"method":"POST","path":"/b","body":{"id":"{from.x}"}},"items":"items"}]`
)

func hcpErrors(t *testing.T, doc string) []DefinitionError {
	t.Helper()
	_, err := ParseAdapterSource(strings.NewReader(doc))
	if err == nil {
		t.Fatal("the source was accepted")
	}
	de, ok := DefinitionErrorsOf(err)
	if !ok {
		t.Fatalf("%v", err)
	}
	return de.List
}

// [REQ-1821] [REQ-1829]
// What is wrong in the steps of a read is reported once, at the read, and not again for each dataset that reads it; the params name the read.
func TestHcpAnErrorInTheStepsOfAReadIsReportedOnceAtTheRead(t *testing.T) {
	list := hcpErrors(t, hcpErrSource(hcpBadFrom, hcpGoodSteps))
	if len(list) != 1 {
		t.Fatalf("%d errors for one cause: %+v", len(list), list)
	}
	e := list[0]
	if e.Code != "source.from_values_invalid" || !strings.HasPrefix(e.Pointer, "/reads/0/steps/1/from") {
		t.Errorf("the error: %+v", e)
	}
	if e.Params["read"] != "rd_a" || e.Params["dataset"] != "" || !strings.Contains(e.Message, "read rd_a") {
		t.Errorf("the read is not named: %+v", e)
	}
}

// [REQ-1820] [REQ-1829]
// A POST that nobody said only reads is refused with the owner of the step named, as a dataset or as a read, and never as a dataset called step.
func TestHcpAnErrorOfARequestOfAStepNamesWhoseStepItIs(t *testing.T) {
	for name, c := range map[string]struct{ read, own, want string }{
		"a step of a read":    {hcpPostSteps, hcpGoodSteps, "read rd_a, step b"},
		"a step of a dataset": {hcpGoodSteps, hcpPostSteps, "dataset ds_own, step b"},
	} {
		list := hcpErrors(t, hcpErrSource(c.read, c.own))
		if len(list) != 1 || !strings.Contains(list[0].Message, c.want) || strings.Contains(list[0].Message, "dataset step") || list[0].Params["dataset"] == "step" {
			t.Errorf("%s: %+v", name, list)
		}
	}
}
