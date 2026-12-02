package ingest

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The rank of a source as a definition gives it, and the number of the rules of the computation as the marks and the safeguards read it
// (ADR-0148 decisions 1 and 12, ADR-0150). Every helper here starts with srk.

// srkSourceWith is the ledger source of the fixtures with the text put before its adapter.
func srkSourceWith(text string) string {
	return strings.Replace(sourceJSON, `"adapter":"file"`, text+`"adapter":"file"`, 1)
}

// [REQ-765]
func TestSrkTheRankOfASourceIsAnIntegerOfZeroOrMoreAndLeftOutIsZero(t *testing.T) {
	for _, c := range []struct{ text, code, at string }{
		{`"rank":-1,`, "source.rank.negative", "/rank"},
		{`"rank":1.5,`, "definition.wrong_kind", "/rank"},
		{`"rank":"1",`, "definition.wrong_kind", "/rank"},
	} {
		_, err := ParseSource(strings.NewReader(srkSourceWith(c.text)))
		de, ok := DefinitionErrorsOf(err)
		if !ok || len(de.List) != 1 || de.List[0].Code != c.code || de.List[0].Pointer != c.at {
			t.Errorf("%s gives %v", c.text, err)
		}
	}
	for text, want := range map[string]int{"": 0, `"rank":0,`: 0, `"rank":3,`: 3} {
		s, err := ParseSource(strings.NewReader(srkSourceWith(text)))
		if err != nil || s.Rank != want {
			t.Errorf("%q gives the rank %d: %v", text, s.Rank, err)
		}
	}
	// a rank of 0 is written as none, so a definition that has none is written as it was
	s, _ := ParseSource(strings.NewReader(srkSourceWith(`"rank":0,`)))
	if text, _ := json.Marshal(s); strings.Contains(string(text), "rank") {
		t.Errorf("a rank of 0 is written: %s", text)
	}
}

// [REQ-765]
func TestSrkARankThatChangesIsAChangeOfTheMappingAndAnotherDefinitionSet(t *testing.T) {
	plain, _ := ParseSource(strings.NewReader(sourceJSON))
	ranked, _ := ParseSource(strings.NewReader(srkSourceWith(`"rank":3,`)))
	if ch := ClassifyChange(plain, ranked); ch.Kind != ChangeMapping || len(ch.Reasons) != 0 {
		t.Errorf("a rank that is set is %+v", ch)
	}
	if ch := ClassifyChange(ranked, plain); ch.Kind != ChangeMapping {
		t.Errorf("a rank that is taken away is %+v", ch)
	}
	hash := func(rank int) kernel.Hash {
		b, err := NewPlanBundle(map[int64]*Plan{4: srkPlan(t, "src_ledger", rank, mappingJSON)})
		if err != nil {
			t.Fatal(err)
		}
		return b.DefinitionSet()
	}
	none, _ := NewPlanBundle(map[int64]*Plan{4: sxScalePlan(t, sourceJSON, mappingJSON)})
	if hash(3) == hash(0) || hash(0) != none.DefinitionSet() {
		t.Error("a rank that changes is not another definition set, or a rank of 0 is another set than none")
	}
}

// [REQ-773]
func TestSrkOtherRulesOfTheComputationComputeEverythingAndAreAReasonOfTheirOwn(t *testing.T) {
	ctx := context.Background()
	live := grdLiveOf(nil)
	codes := func(m SourceMarks) []string {
		rs, err := GuardReasons(ctx, GuardInput{Datasets: []string{"a"}, Received: []ReportDataset{{Dataset: "a", Coverage: string(CoverageComplete)}}, Marks: m}, live)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rs {
			out = append(out, r.Code)
		}
		return out
	}
	rules := SourceMarks{RulesChanged: true}
	both := SourceMarks{RulesChanged: true, SetChanged: true}
	switch {
	case !slices.Equal(codes(rules), []string{GuardRulesChanged}):
		t.Errorf("other rules only give %v", codes(rules))
	case !slices.Equal(codes(both), []string{GuardRulesChanged, GuardDefinitionsChanged}):
		t.Errorf("other rules and other definitions give %v", codes(both))
	case !slices.Equal(codes(SourceMarks{First: true, RulesChanged: true, SetChanged: true}), []string{GuardFirstApply}):
		t.Errorf("a first apply gives %v", codes(SourceMarks{First: true, RulesChanged: true}))
	}
	// other rules compute everything; the problems of the definitions are made again only when the definitions changed
	if !rules.Full() || rules.Recheck() || !both.Recheck() {
		t.Errorf("other rules: full %t, recheck %t", rules.Full(), rules.Recheck())
	}
	stops := func(policy func([]string) (GuardPolicy, error), m SourceMarks, accept ...string) bool {
		p, err := policy(accept)
		if err != nil {
			t.Fatal(err)
		}
		v, err := (&Safeguard{Policy: p, Live: live}).JudgeRun(ctx, GuardInput{Datasets: []string{"a"}, Received: []ReportDataset{{Dataset: "a", Coverage: string(CoverageComplete)}}, Marks: m})
		if err != nil {
			t.Fatal(err)
		}
		return v.Stop
	}
	switch {
	case !stops(ServicePolicy, rules):
		t.Error("the service does not stop for other rules")
	case stops(ServicePolicy, rules, GuardRulesChanged):
		t.Error("the service stops for other rules it was told to accept")
	case !stops(ServicePolicy, both, GuardRulesChanged), !stops(ServicePolicy, both, GuardDefinitionsChanged):
		t.Error("one of two reasons accepted lets the run go")
	case stops(ServicePolicy, both, GuardRulesChanged, GuardDefinitionsChanged):
		t.Error("both reasons accepted stop the run")
	case stops(CommandLinePolicy, rules), stops(CommandLinePolicy, both):
		t.Error("the command line stops for other rules, which it lets go as it lets other definitions go")
	}
	if !slices.Contains(GuardCodes(), GuardRulesChanged) || !sort.StringsAreSorted(GuardCodes()) || ComputationRules < 2 {
		t.Errorf("the codes are %v and the rules %d", GuardCodes(), ComputationRules)
	}
	if _, err := ServicePolicy([]string{"rules_changed"}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a word that is no reason is taken: %v", err)
	}
}
