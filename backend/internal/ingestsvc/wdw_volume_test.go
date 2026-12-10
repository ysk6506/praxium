package ingestsvc_test

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// The volume a stream leaves behind (REQ-1304, ADR-0228): events that come every second for a while, applied every two seconds, as a server does. What is counted is
// what the record of runs, the signals and the judgements of the alerts would hold: the runs made, the signal points the told runs and the minutes make (the points that
// observe.FromRun and observe.FromStream make, which the server keeps), and how often the alerts are asked to judge. The seconds default to 60 and the measure of the
// ADR is made with PRAXIUM_STREAM_VOLUME_SECONDS=600.

type wdvTally struct {
	// runsMade is how many runs the record of runs opened (and, for a chunk, removed again) and runsHeld how many of them stay in it.
	runsMade, runsHeld   int64
	told, chunks, judged int
	signals              int
	chunksApplied        int
}

func wdvSeconds(t *testing.T) int {
	if v := os.Getenv("PRAXIUM_STREAM_VOLUME_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 10 {
			t.Fatalf("PRAXIUM_STREAM_VOLUME_SECONDS is a number of seconds from 10: %q", v)
		}
		return n
	}
	return 60
}

// wdvRun sends perSecond events a second to the source for the seconds, applies them every two seconds, closes what is open and counts. mixed says that one of the
// events of every second makes a new server (a version), where the others change the power state (volatile values).
func wdvRun(t *testing.T, seconds, perSecond int, mixed bool) wdvTally {
	e := svcOpen(t)
	e.stmDefine(map[string][]map[string]any{})
	clock := kernel.NewManualClock(svcT0)
	var tally wdvTally
	h := &wdwHooks{}
	s, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Clock = clock; h.wire(c) })
	servers := make([]ingest.ChangeEvent, perSecond)
	for i := range servers {
		servers[i] = stmEvent("ds_sv", "seed"+strconv.Itoa(i), stmRec("S"+strconv.Itoa(i), ""))
	}
	wdwStep(t, e, s, clock, servers...)
	clock.Advance(11 * time.Minute)
	wdwDue(t, e, s)
	base, kept := e.svcInt(`SELECT last_value FROM sync_run_no_seq`), e.svcInt(`SELECT count(*) FROM sync_run WHERE kind = 'stream'`)
	h.mu.Lock()
	h.changed, h.chunks, h.stats = nil, nil, nil
	h.mu.Unlock()

	next := 0
	for sec := 1; sec <= seconds; sec++ {
		var batch []ingest.ChangeEvent
		for i := range perSecond {
			id := "S" + strconv.Itoa(i)
			if mixed && i == 0 {
				next++
				batch = append(batch, stmEvent("ds_sv", "new"+strconv.Itoa(next), stmRec("N"+strconv.Itoa(next), "")))
				continue
			}
			state := []string{"on", "off"}[sec%2]
			batch = append(batch, stbPower(id, "pw"+strconv.Itoa(sec)+"-"+strconv.Itoa(i), state, clock.Now()))
		}
		if _, err := s.PushEvents(e.ctx, "svc", "src_stm", batch); err != nil {
			t.Fatal(err)
		}
		clock.Advance(time.Second)
		if sec%2 == 0 {
			no, started, err := s.FlushStream(e.ctx, "svc", "src_stm")
			if err != nil || !started {
				t.Fatalf("the flush at %d: %v %v", sec, started, err)
			}
			if d := e.svcAwait(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
				t.Fatalf("the chunk at %d: %+v %v", sec, d.res, d.err)
			}
			tally.chunksApplied++
		}
		wdwDue(t, e, s) // the tick of the server: open runs that are due, and the minutes that are over
	}
	clock.Advance(11 * time.Minute)
	wdwDue(t, e, s)
	s.Close(10 * time.Second) // tells the minute that is left

	tally.runsMade = e.svcInt(`SELECT last_value FROM sync_run_no_seq`) - base
	tally.runsHeld = e.svcInt(`SELECT count(*) FROM sync_run WHERE kind = 'stream'`) - kept
	h.mu.Lock()
	defer h.mu.Unlock()
	tally.told, tally.chunks = len(h.changed), len(h.chunks)
	tally.judged = len(h.changed) // the desk of the observability asks for a judgement of the KG each time it is told a run
	for _, rc := range h.changed {
		tally.signals += len(observe.FromRun(observe.RunFacts{Run: rc.Run, KG: rc.KG.String(), Source: rc.Source, Stage: rc.End.Stage, Left: rc.Left, Class: rc.End.Class,
			Code: rc.End.Code, Started: rc.Started, Ended: rc.Ended, Set: rc.Set, Report: rc.Report, Guard: rc.Guard, Times: rc.Times, Stream: rc.Stream}))
	}
	for _, st := range h.stats {
		tally.signals += len(observe.FromStream(observe.StreamFacts{KG: st.KG.String(), Source: st.Source, Minute: st.Minute, Received: st.Received, Applied: st.Applied,
			Chunks: st.Chunks, Failed: st.Failed, LagMax: st.LagMax}))
		if st.Failed > 0 {
			tally.judged++
		}
	}
	return tally
}

// [REQ-1304]
// Events that come every second leave a number of runs, signals and judgements that does not grow with the events: changes of volatile values make no run and a few
// points for each minute; changes that make versions make one run for each open run, told once.
func TestWdvTheVolumeOfAStreamDoesNotGrowWithItsEvents(t *testing.T) {
	seconds := wdvSeconds(t)
	chunks := seconds / 2
	for name, mixed := range map[string]bool{"volatile only": false, "mixed": true} {
		tally := wdvRun(t, seconds, 5, mixed)
		minutes := (seconds + 59) / 60
		t.Logf("%s, %d s at 5 events a second, %d chunks: runs made %d, runs held %d, runs told %d, chunks told %d, signal points %d, judgements asked %d",
			name, seconds, tally.chunksApplied, tally.runsMade, tally.runsHeld, tally.told, tally.chunks, tally.signals, tally.judged)
		if tally.chunksApplied != chunks || tally.chunks != chunks {
			t.Fatalf("%s: every chunk is told to the events of the KG: %+v", name, tally)
		}
		wantRuns := int64(0)
		if mixed {
			wantRuns = 1
		}
		if tally.runsHeld != wantRuns || tally.told != int(wantRuns) {
			t.Errorf("%s: runs in the record %d and told %d, want %d", name, tally.runsHeld, tally.told, wantRuns)
		}
		// the points of the minutes: at most the datasets, the wait and the failures for each minute, and those of the run that is told once
		if bound := (minutes+1)*5 + 60*int(wantRuns); tally.signals > bound {
			t.Errorf("%s: %d signal points, at most %d", name, tally.signals, bound)
		}
	}
}
