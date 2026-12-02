package ingest

import (
	"context"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The query of a page of the record problems and the reasons the runner keeps of a run the safeguards let go on (ADR-0154). Every helper
// and type here starts with cfv; cfvKeeper declares the method of the port it is (KeepGuard), which no other test file of the folder declares
// or calls.

// [REQ-776]
func TestCfvAQueryOfTheRecordProblemsIsHeldToItsLimitItsKindsAndItsPlace(t *testing.T) {
	good := []ProblemQuery{{Limit: 1}, {Limit: MaxProblemPage, Kinds: []string{ProblemSourceConflict, ProblemMissingName}, Count: true},
		{Limit: 5, After: &ProblemPlace{Dataset: "ds", Key: "k", Given: 1}}}
	for _, q := range good {
		if err := q.Validate(); err != nil {
			t.Errorf("%+v: %v", q, err)
		}
	}
	bad := []ProblemQuery{{}, {Limit: MaxProblemPage + 1}, {Limit: 1, Kinds: []string{"not_a_kind"}}, {Limit: 1, After: &ProblemPlace{Dataset: "ds"}}}
	for _, q := range bad {
		if err := q.Validate(); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("%+v: %v", q, err)
		}
	}
	kinds := RecordProblemKinds()
	if len(kinds) != 17 || !slices.Contains(kinds, ProblemContextParent) || !slices.Contains(kinds, ProblemSourceConflict) {
		t.Errorf("the kinds: %v", kinds)
	}
	if KeyText("a"+keySep+"b"+keySep+"c") != "a|b|c" || KeyText("plain") != "plain" {
		t.Error("the text of a key")
	}
	// the order is the dataset, the key, the field, the kind and the reason, each by its bytes
	list := []RecordProblem{
		{Dataset: "ds_b", Key: "1"}, {Dataset: "ds_a", Key: "9"}, {Dataset: "ds_a", Key: "10"}, {Dataset: "ds_a", Key: "10", Field: "x"},
		{Dataset: "ds_a", Key: "10", Field: "x", Kind: "b"}, {Dataset: "ds_a", Key: "10", Field: "x", Kind: "a", Reason: "z"},
		{Dataset: "ds_a", Key: "10", Field: "x", Kind: "a", Reason: "Z"},
	}
	sort.Slice(list, func(i, j int) bool { return ProblemBefore(list[i], list[j]) })
	var got []string
	for _, p := range list {
		got = append(got, p.Dataset+"/"+p.Key+"/"+p.Field+"/"+p.Kind+"/"+p.Reason)
	}
	want := "ds_a/10/// ds_a/10/x// ds_a/10/x/a/Z ds_a/10/x/a/z ds_a/10/x/b/ ds_a/9/// ds_b/1///"
	if strings.Join(got, " ") != want {
		t.Errorf("the order is %s", strings.Join(got, " "))
	}
	if ProblemBefore(list[0], list[0]) {
		t.Error("a problem is before itself")
	}
}

// cfvKeeper is a store of the runner that keeps the reasons it is given.
type cfvKeeper struct {
	FlowStore
	kept []string
}

func (k *cfvKeeper) KeepGuard(_ context.Context, l RunLease, verdict string) error {
	k.kept = append(k.kept, verdict)
	if l.No == 0 {
		return kernel.Errorf(CodeRunLeaseLost, "no run")
	}
	return nil
}

// [REQ-994]
func TestCfvTheRunnerKeepsTheReasonsOfARunTheSafeguardsLetGoOnWhenItsStoreKeepsThem(t *testing.T) {
	k := &cfvKeeper{}
	r := &flowRun{f: &Flow{Store: k}, lease: RunLease{No: 3}, work: context.Background()}
	reasons := []GuardReason{{Code: GuardDefinitionsChanged}, {Code: GuardIncomplete, Datasets: 2, LeftOut: 1}}
	if err := r.keepGuard(reasons); err != nil || len(k.kept) != 1 || k.kept[0] != VerdictText(reasons) {
		t.Fatalf("the reasons kept: %v %v", k.kept, err)
	}
	if err := r.keepGuard(nil); err != nil || len(k.kept) != 1 {
		t.Errorf("no reason is kept as none: %v %v", k.kept, err)
	}
	r.lease.No = 0
	if err := r.keepGuard(reasons); kernel.CodeOf(err) != CodeRunLeaseLost {
		t.Errorf("the error of the store is the runner's: %v", err)
	}
	// a store that does not keep them is not asked
	plain := &flowRun{f: &Flow{Store: struct{ FlowStore }{}}, lease: RunLease{No: 3}, work: context.Background()}
	if err := plain.keepGuard(reasons); err != nil {
		t.Errorf("a store that keeps nothing: %v", err)
	}
	// what a record keeps is read back, and a text that is none gives none
	if got := GuardReasonsOf([]byte(VerdictText(reasons))); len(got) != 2 || got[1] != reasons[1] {
		t.Errorf("the reasons read back: %+v", got)
	}
	for _, text := range []string{"", "null", "[{", `{"code":"x"}`} {
		if got := GuardReasonsOf([]byte(text)); len(got) != 0 {
			t.Errorf("%q gives %+v", text, got)
		}
	}
}
