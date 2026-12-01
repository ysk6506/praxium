package ingest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The runner of the new flow on fakes (ADR-0129): the order of the steps and of the moves of the run, the branch table it goes on by, the
// waits, how a run ends and how it is left.

// [REQ-989]
func TestFlwARunGoesThroughTheStepsAndTheStagesInTheOrderOfTheDesign(t *testing.T) {
	k := flwKitOf(t)
	res, err := flwGo(k, context.Background(), nil)
	if err != nil || res.End.Stage != RunSucceeded || res.Left != "" {
		t.Fatalf("the run came out as %+v: %v", res, err)
	}
	want := "Receive Begin:identify Begin:expand Begin:objects Begin:links Begin:isolate Begin:diff TallyProblems Advance:applying StagedProgress " +
		"Chunk Chunk Chunk Advance:volatile Volatile Volatile Advance:settling Begin:settle Seal Settle:1 Settle:2 Settle:3 Settle:4 Settle:5 Settle:6 Settle:7 Settle:8"
	if got := k.f.flwCalls("Receive", "Begin:", "Tally", "Advance:", "Staged", "Chunk", "Volatile", "Seal", "Settle:"); got != want {
		t.Errorf("the run went\n%s\nand the design says\n%s", got, want)
	}
	if k.f.rdfDiffer.began != 1 || res.Report.Diff.Chunks != 3 || res.Report.At != "2031-01-01T00:00:00Z" || len(res.Report.Problems) != 1 {
		t.Errorf("the comparison began %d times, and the report is %+v", k.f.rdfDiffer.began, res.Report)
	}
	// the lease of the KG is taken for the apply, renewed after each chunk and interval, and let go once the graph is confirmed
	if got := strings.Count(k.f.flwCalls("RenewLease"), "RenewLease"); got != 4 {
		t.Errorf("the lease of the KG was renewed %d times", got)
	}
	if k.scratch.taken != 1 || k.scratch.freed != 1 {
		t.Errorf("the lease of the KG was taken %d times and let go %d times", k.scratch.taken, k.scratch.freed)
	}
}

// [REQ-989]
func TestFlwARunTakenOverGoesOnFromTheStepItsRecordSaysAndDoesNotBeginAStepThatIsPastAgain(t *testing.T) {
	cases := []struct {
		name  string
		owns  bool
		job   int
		begun []string
		units map[string]int
		want  string
	}{
		{"the tables are not the run's", false, RunJobIsolate, nil, nil, "rawdiff Begin:identify Begin:expand Begin:objects Begin:links Begin:isolate Begin:diff"},
		{"the comparison", true, RunJobRawDiff, nil, nil, "rawdiff Begin:identify Begin:expand Begin:objects Begin:links Begin:isolate Begin:diff"},
		{"the identification", true, RunJobIdentify, []string{"identify"}, map[string]int{"identify": 2}, "Unit:identify Unit:identify Begin:expand Begin:objects Begin:links Begin:isolate Begin:diff"},
		{"the expansion", true, RunJobExpand, []string{"expand"}, map[string]int{"expand": 1}, "Unit:expand Begin:objects Begin:links Begin:isolate Begin:diff"},
		{"the objects", true, RunJobRecompute, []string{"objects"}, nil, "Begin:links Begin:isolate Begin:diff"},
		{"the links", true, RunJobRecompute, []string{"objects", "links"}, nil, "Begin:isolate Begin:diff"},
		{"the isolation", true, RunJobIsolate, []string{"isolate"}, nil, "Begin:diff"},
		{"the difference", true, RunJobDiff, []string{"diff"}, map[string]int{"diff": 1}, "Unit:diff"},
	}
	for _, c := range cases {
		k := flwKitOf(t)
		f := k.f
		f.stage, f.recv, f.owns, f.job = RunComputing, true, c.owns, c.job
		for _, s := range c.begun {
			f.begun[s] = true
		}
		for s, n := range c.units {
			f.units[s] = n
		}
		// the run began its steps with what the runner gives them
		b := k.flow.Plans
		f.at = k.flow.Clock.Now()
		f.seen, f.scheme, f.defs = RunTimeText(f.at), b.recomputeStart(f.at, FlowSizes{}).SchemesText(), b.linksStart(FlowSizes{}).DefsText()
		res, err := flwGo(k, context.Background(), nil)
		if err != nil || res.End.Stage != RunSucceeded {
			t.Fatalf("%s: the run came out as %+v: %v", c.name, res, err)
		}
		got := f.flwCalls("Begin:", "Unit:", "Receive")
		got = strings.TrimSuffix(strings.SplitN(got, " Begin:settle", 2)[0], " ")
		if f.rdfDiffer.began > 0 {
			got = "rawdiff " + got
		}
		if got != c.want {
			t.Errorf("%s: the run went on with\n%s\nand the table says\n%s", c.name, got, c.want)
		}
	}
	if _, err := computeFrom(RunState{OwnsCalc: true, CalcJob: 9}); kernel.CodeOf(err) != kernel.CodeInternal {
		t.Errorf("a job that is not one: %v", err)
	}
}

// [REQ-989]
func TestFlwARunWaitsAtTheGateWithoutReceivingAgainAndIsLeftWhenEveryWaitFindsItTaken(t *testing.T) {
	k := flwKitOf(t)
	k.f.gate = 3 // the receiving finds it taken, and two moves after it
	res, err := flwGo(k, context.Background(), nil)
	if err != nil || res.End.Stage != RunSucceeded || k.sleeps != 2 || strings.Count(k.f.flwCalls("Receive"), "Receive") != 1 {
		t.Fatalf("the run came out as %+v (%v) after %d waits: %s", res, err, k.sleeps, k.f.flwCalls("Receive", "Advance:"))
	}
	if got := strings.Count(k.f.flwCalls("RenewRun"), "RenewRun"); got < 2 {
		t.Errorf("the lease of the run was renewed %d times while it waited", got)
	}
	k = flwKitOf(t)
	k.f.gate = 10
	res, err = flwGo(k, context.Background(), nil)
	if err != nil || res.Left != LeftGate || res.End.Stage != "" || k.f.stage != RunReceiving || k.sleeps != 3 {
		t.Fatalf("a run whose gate stays taken came out as %+v (%v) after %d waits", res, err, k.sleeps)
	}
	// taken over, it does not receive again
	k.f.log, k.f.gate = nil, 0
	if res, err = flwGo(k, context.Background(), nil); err != nil || res.End.Stage != RunSucceeded || k.f.flwCalls("Receive") != "" {
		t.Fatalf("the run taken over came out as %+v (%v): %s", res, err, k.f.flwCalls("Receive"))
	}
	// a wait that the server's going down cuts short leaves the run
	k = flwKitOf(t)
	k.f.gate = 10
	ctx, cancel := context.WithCancel(context.Background())
	k.flow.Wait.Sleep = func(context.Context, time.Duration) error { cancel(); return context.Canceled }
	if res, err = flwGo(k, ctx, nil); err != nil || res.Left != LeftShutdown {
		t.Fatalf("a run whose server went down while it waited came out as %+v: %v", res, err)
	}
}
