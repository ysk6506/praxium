package ingest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The safeguards (ADR-0130): the reasons they find, the two policies and what they accept, and what the runner gives them and keeps of a run
// they stop. Every helper here starts with grd; the counter of the objects alive declares a method (LiveObjects) no other test file of this
// folder declares or calls.

// grdLive is a counter of the objects alive: alive is how many each type has, asked the bounds it was asked (a type it was not asked is
// not read). It counts as a table does that is read up to the bound.
type grdLive struct {
	alive map[int]int
	asked map[int]int
	err   error
}

func (l *grdLive) LiveObjects(_ context.Context, _ graph.KGID, bounds map[int]int) (map[int]int, error) {
	out := map[int]int{}
	for no, b := range bounds {
		l.asked[no] = b
		out[no] = min(l.alive[no], b)
	}
	return out, l.err
}

func grdLiveOf(alive map[int]int) *grdLive { return &grdLive{alive: alive, asked: map[int]int{}} }

// grdLoss is the reasons of mass loss of the objects closed by type, with the types alive given.
func grdLoss(t *testing.T, live *grdLive, closed ...GuardClosed) []GuardReason {
	t.Helper()
	in := GuardInput{Datasets: []string{"ds"}, Received: []ReportDataset{{Dataset: "ds", Coverage: string(CoverageComplete)}}, Closed: closed}
	reasons, err := GuardReasons(context.Background(), in, live)
	if err != nil {
		t.Fatal(err)
	}
	return reasons
}

// [REQ-993]
func TestGrdAMassLossIsATenthOfTheTypeAndFiveOrFiveHundredAndEachTypeIsCountedUpToTenTimesWhatItCloses(t *testing.T) {
	cases := []struct {
		name   string
		closed int
		alive  int
		stops  bool
		asked  int // the bound the type was counted up to, 0 when it was not counted
	}{
		{"five of fifty is a tenth", 5, 50, true, 51},
		{"five of fifty-one is less", 5, 51, false, 51},
		{"four of four is fewer than five", 4, 4, false, 0},
		{"six of sixty is a tenth", 6, 60, true, 61},
		{"499 of 4,990 is a tenth", 499, 4990, true, 4991},
		{"499 of 4,991 is less", 499, 4991, false, 4991},
		{"500 of a million is a mass loss whatever the size", 500, 1_000_000, true, 0},
	}
	for _, c := range cases {
		live := grdLiveOf(map[int]int{7: c.alive})
		reasons := grdLoss(t, live, GuardClosed{TypeNo: 7, Type: "Rack", Rows: c.closed})
		if got := len(reasons) == 1 && reasons[0].Code == GuardMassLoss; got != c.stops {
			t.Errorf("%s: the reasons are %+v", c.name, reasons)
		}
		if live.asked[7] != c.asked {
			t.Errorf("%s: the type was counted up to %d, not %d", c.name, live.asked[7], c.asked)
		}
		if c.stops && (reasons[0].Type != "Rack" || reasons[0].Closed != c.closed || (c.asked > 0) != (reasons[0].Live == c.alive)) {
			t.Errorf("%s: the numbers of the reason are %+v", c.name, reasons[0])
		}
	}
	// two types: each is judged by its own objects, and the closed rows of one type in two lines are added up
	live := grdLiveOf(map[int]int{3: 60, 9: 61})
	reasons := grdLoss(t, live, GuardClosed{TypeNo: 9, Type: "Host", Rows: 6}, GuardClosed{TypeNo: 3, Type: "Rack", Rows: 2}, GuardClosed{TypeNo: 3, Type: "Rack", Rows: 4})
	if len(reasons) != 1 || reasons[0].Type != "Rack" || reasons[0].Closed != 6 || reasons[0].Live != 60 || len(live.asked) != 2 {
		t.Errorf("the reasons of two types are %+v, counted %v", reasons, live.asked)
	}
	// a counter that fails fails the judgment
	broken := grdLiveOf(map[int]int{3: 60})
	broken.err = errors.New("broken")
	if _, err := GuardReasons(context.Background(), GuardInput{Closed: []GuardClosed{{TypeNo: 3, Rows: 6}}}, broken); err == nil {
		t.Error("a counter that fails gave reasons")
	}
	policy, err := ServicePolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := (&Safeguard{Policy: policy, Live: broken}).JudgeRun(context.Background(), GuardInput{Closed: []GuardClosed{{TypeNo: 3, Rows: 6}}}); err == nil || v.Stop {
		t.Errorf("the safeguards whose counter fails judged %+v", v)
	}
}

// [REQ-993]
func TestGrdTheCommandLineStopsForAMassLossAndASourceLeftOutWholeTheServiceForEveryReasonAndAnAcceptedReasonDoesNot(t *testing.T) {
	ctx := context.Background()
	complete := ReportDataset{Dataset: "a", Coverage: string(CoverageComplete)}
	inputs := map[string]GuardInput{
		"first":     {Datasets: []string{"a"}, Received: []ReportDataset{complete}, Marks: SourceMarks{First: true}},
		"changed":   {Datasets: []string{"a"}, Received: []ReportDataset{complete}, Marks: SourceMarks{SetChanged: true}},
		"seen only": {Datasets: []string{"a", "b"}, Received: []ReportDataset{complete, {Dataset: "b", Coverage: string(CoverageSeenOnly)}}},
		"one out":   {Datasets: []string{"a", "b"}, Received: []ReportDataset{complete, {Dataset: "b", Coverage: string(CoverageIncomplete)}}},
		"all out":   {Datasets: []string{"a", "b"}, Received: []ReportDataset{{Dataset: "a", Coverage: string(CoverageIncomplete)}}},
		"loss":      {Datasets: []string{"a"}, Received: []ReportDataset{complete}, Closed: []GuardClosed{{TypeNo: 1, Type: "Rack", Rows: 500}}},
		"nothing":   {Datasets: []string{"a"}, Received: []ReportDataset{complete}},
	}
	want := map[string]struct {
		code         string
		cli, service bool
	}{
		"first": {GuardFirstApply, false, true}, "changed": {GuardDefinitionsChanged, false, true}, "seen only": {GuardIncomplete, false, true},
		"one out": {GuardIncomplete, false, true}, "all out": {GuardIncomplete, true, true}, "loss": {GuardMassLoss, true, true}, "nothing": {"", false, false},
	}
	cli, err := CommandLinePolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	service, err := ServicePolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "changed", "seen only", "one out", "all out", "loss", "nothing"} {
		w := want[name]
		for _, p := range []struct {
			policy GuardPolicy
			stops  bool
		}{{cli, w.cli}, {service, w.service}} {
			v, err := (&Safeguard{Policy: p.policy, Live: grdLiveOf(nil)}).JudgeRun(ctx, inputs[name])
			if err != nil || v.Stop != p.stops || (w.code == "") != (len(v.Reasons) == 0) || (w.code != "" && v.Reasons[0].Code != w.code) {
				t.Errorf("%s by the %s policy: %+v %v", name, p.policy.name, v, err)
			}
			if v.Stop && (v.Code != string(CodeGuardStop) || !v.Reasons[0].Stop) {
				t.Errorf("%s: a stop is coded %q with %+v", name, v.Code, v.Reasons)
			}
		}
	}
	out := inputs["one out"].Received
	if r, _ := incompleteReason(inputs["all out"]); r.Datasets != 2 || r.LeftOut != 2 || r.SeenOnly != 0 {
		t.Errorf("a dataset not given and one left out: %+v", r)
	}
	if r, _ := incompleteReason(GuardInput{Datasets: []string{"a", "b"}, Received: append(out[:1:1], ReportDataset{Dataset: "b", Coverage: string(CoverageSeenOnly)})}); r.LeftOut != 0 || r.SeenOnly != 1 {
		t.Errorf("a dataset seen only: %+v", r)
	}
	// what is accepted does not stop; what is not, still does; a code that is not one is refused
	accepted, err := ServicePolicy([]string{GuardFirstApply, GuardIncomplete})
	if err != nil {
		t.Fatal(err)
	}
	for name, stops := range map[string]bool{"first": false, "all out": false, "changed": true} {
		v, err := (&Safeguard{Policy: accepted, Live: grdLiveOf(nil)}).JudgeRun(ctx, inputs[name])
		if err != nil || v.Stop != stops || len(v.Reasons) != 1 {
			t.Errorf("%s with first_apply and incomplete accepted: %+v %v", name, v, err)
		}
	}
	both := inputs["loss"]
	both.Marks.First = true
	if v, _ := (&Safeguard{Policy: accepted, Live: grdLiveOf(nil)}).JudgeRun(ctx, both); !v.Stop || len(v.Reasons) != 2 || v.Reasons[0].Stop || !v.Reasons[1].Stop {
		t.Errorf("a first apply that is accepted and a mass loss that is not: %+v", v)
	}
	for _, bad := range [][]string{{"mass"}, {GuardMassLoss, "everything"}} {
		if _, err := CommandLinePolicy(bad); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("the codes %v were accepted: %v", bad, err)
		}
		if _, err := ServicePolicy(bad); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("the codes %v were accepted by the service: %v", bad, err)
		}
	}
	if (GuardPolicy{}).Stops(GuardReason{Code: GuardMassLoss}) {
		t.Error("a policy that is not one stops")
	}
	if _, err := (&Safeguard{}).JudgeRun(ctx, inputs["loss"]); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("safeguards without a policy or a counter: %v", err)
	}
	if _, err := (&Safeguard{Policy: cli, Live: grdLiveOf(nil)}).Judge(ctx, RunReport{}); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("the safeguards judged a report alone: %v", err)
	}
}

// [REQ-994]
func TestGrdTheRunnerGivesTheSafeguardsTheDatasetsOfTheSourceAndEndsARunTheyStopWithTheirCodeAndReasons(t *testing.T) {
	// the fake run received no dataset of its source: every one is left out, which both policies stop
	for _, p := range []func([]string) (GuardPolicy, error){CommandLinePolicy, ServicePolicy} {
		policy, err := p(nil)
		if err != nil {
			t.Fatal(err)
		}
		k := flwKitOf(t)
		k.flow.Guard = &Safeguard{Policy: policy, Live: grdLiveOf(nil)}
		res, err := flwGo(k, context.Background(), nil)
		if err != nil || res.End.Stage != RunCanceled || res.End.Code != string(CodeGuardStop) || k.f.flwCalls("Advance:applying") != "" {
			t.Fatalf("a run the %s policy stopped came out as %+v: %v", policy.name, res, err)
		}
		if res.End.Verdict != `[{"code":"incomplete","datasets":2,"left_out":2,"stop":true}]` || k.f.end != res.End {
			t.Errorf("the end of the run keeps %q (%+v)", res.End.Verdict, k.f.end)
		}
	}
	// accepted, the run goes on to its end
	policy, err := ServicePolicy([]string{GuardIncomplete})
	if err != nil {
		t.Fatal(err)
	}
	k := flwKitOf(t)
	k.flow.Guard = &Safeguard{Policy: policy, Live: grdLiveOf(nil)}
	if res, err := flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded || res.End.Verdict != "" {
		t.Errorf("a run whose reason was accepted came out as %+v: %v", res, err)
	}
	// a verdict is kept by a run that is canceled only, and only a discarded run marks its source
	for _, end := range []RunEnd{{Stage: RunSucceeded, Verdict: "[]"}, {Stage: RunFailed, Class: EndConfig, Verdict: "[]"}, {Stage: RunCanceled, Full: true}} {
		if err := end.Validate(); kernel.CodeOf(err) != kernel.CodeInvalidValue {
			t.Errorf("the end %+v: %v", end, err)
		}
	}
	if err := (RunEnd{Stage: RunDiscarded, Full: true}).Validate(); err != nil {
		t.Error(err)
	}
	if VerdictText(nil) != "" || !strings.HasPrefix(VerdictText([]GuardReason{{Code: GuardFirstApply}}), `[{"code":"first_apply"`) {
		t.Error("the text of a verdict")
	}
}

// [REQ-995]
func TestGrdTheMarksSayARunComputesEverythingWhenTheKGIsMarkedOrTheDefinitionsChanged(t *testing.T) {
	for _, c := range []struct {
		m    SourceMarks
		full bool
	}{{SourceMarks{}, false}, {SourceMarks{FullReceive: true, First: true}, false}, {SourceMarks{FullCompute: true}, true}, {SourceMarks{SetChanged: true}, true}} {
		if c.m.Full() != c.full {
			t.Errorf("the marks %+v say full %v", c.m, c.m.Full())
		}
	}
	b := flwBundle(t)
	if st := b.identifyStart(FlowSizes{}, true); !st.Full || !b.expandStart(FlowSizes{}, true).Full || b.identifyStart(FlowSizes{}, false).Full {
		t.Error("the starts of the identification and the expansion are not of everything as asked")
	}
	closed := b.closedOf(DiffCounts{Tally: []DiffTally{{Kind: DiffObject, TypeNo: 1, Change: DiffRetired, Rows: 3}, {Kind: DiffObject, TypeNo: 1, Change: DiffAdded, Rows: 9},
		{Kind: DiffLink, TypeNo: 1, Change: DiffRetired, Rows: 9}, {Kind: DiffObject, TypeNo: 32000, Change: DiffRetired, Rows: 2}}})
	if len(closed) != 2 || closed[0].Rows != 3 || closed[0].Type == "" || closed[1].Type != "#32000" {
		t.Errorf("the objects closed by type: %+v", closed)
	}
}

// [REQ-996]
func TestGrdADiscardEndsTheRunAndMarksItsSourceOnceItsApplyIsCompleteAndTakesBackChunksApplied(t *testing.T) {
	ctx := context.Background()
	lease := RunLease{No: 0, Attempt: 1, Owner: "server-a", Term: 0}
	cases := []struct {
		name           string
		stage          RunStage
		chunks, done   int
		full, abandons bool
	}{
		{"receiving", RunReceiving, 0, 0, false, false},
		{"computing", RunComputing, 0, 0, false, false},
		{"waiting for a confirmation", RunAwaitingConfirmation, 0, 0, false, false},
		{"applying, not begun", RunApplying, 3, 0, false, false},
		{"applying, between chunks", RunApplying, 3, 1, false, true},
		{"applying, complete", RunApplying, 3, 3, true, false},
		{"volatile", RunVolatile, 3, 3, true, false},
		{"settling", RunSettling, 3, 3, true, false},
	}
	for _, c := range cases {
		k := flwKitOf(t)
		k.f.stage, k.f.chunks, k.f.applied = c.stage, c.chunks, c.done
		end, err := k.flow.Discard(ctx, lease)
		want := RunEnd{Stage: RunDiscarded, Code: string(CodeRunDiscarded), Full: c.full}
		if err != nil || end != want || k.f.end != want || (k.f.flwCalls("Abandon") != "") != c.abandons {
			t.Errorf("%s: discarded as %+v (%v), abandon %q", c.name, end, err, k.f.flwCalls("Abandon"))
		}
		if k.scratch.taken != k.scratch.freed {
			t.Errorf("%s: %d leases of the KG taken and %d let go", c.name, k.scratch.taken, k.scratch.freed)
		}
	}
	k := flwKitOf(t)
	k.f.stage = RunSucceeded
	if _, err := k.flow.Discard(ctx, lease); kernel.CodeOf(err) != CodeRunStage {
		t.Errorf("a run that is over was discarded: %v", err)
	}
	k = flwKitOf(t)
	k.f.fail["RunState"] = []error{errors.New("broken")}
	if _, err := k.flow.Discard(ctx, lease); err == nil {
		t.Error("a run whose state could not be read was discarded")
	}
	k = flwKitOf(t)
	k.f.stage, k.f.chunks = RunApplying, 3
	k.f.fail["StagedProgress"] = []error{errors.New("broken")}
	if _, err := k.flow.Discard(ctx, lease); err == nil || k.f.end.Stage != "" {
		t.Errorf("a run whose apply could not be read was discarded: %v", err)
	}
	k = flwKitOf(t)
	k.f.fail["EndRunEmptied"] = []error{errors.New("broken")}
	if _, err := k.flow.Discard(ctx, lease); err == nil {
		t.Error("a discard that was not written came back as done")
	}
	if _, err := (&Flow{}).Discard(ctx, lease); kernel.CodeOf(err) != kernel.CodeInvalidValue {
		t.Errorf("a discard with no stores: %v", err)
	}
}
