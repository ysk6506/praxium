package ingestsvc

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// gatRuns is a record of runs that lists the runs it was given.
type gatRuns []ingest.RunRecord

func (g gatRuns) ListRuns(_ context.Context, f ingest.RunFilter) ([]ingest.RunRecord, error) {
	var out []ingest.RunRecord
	for _, r := range g {
		if f.Before == 0 || r.No < f.Before {
			out = append(out, r)
		}
	}
	return out, nil
}

// [REQ-1963]
// The runs that keep a KG from moving to a definition set are the runs in flight that keep no set or another of a number not above it. A run that waits for a person is not
// one (it takes the newest set when it is confirmed) and neither is a run of a set above (it brings the KG on itself); a run of the same set is not one; the run the
// caller names as the exception is not one.
func TestGatTheRunsThatKeepAKGFromMovingToASetAreTheOnesBeforeIt(t *testing.T) {
	set := func(no int64) kernel.Hash { return kernel.HashBytes([]byte{byte(no)}) }
	kg := graph.KGID{}
	target := Definitions{No: 5, Hash: set(5)}
	run := func(no int64, stage ingest.RunStage, setNo int64) ingest.RunRecord {
		r := ingest.RunRecord{No: no, Stage: stage, SetNo: setNo}
		if setNo >= 0 {
			r.SetHash = set(setNo)
		}
		return r
	}
	cases := []struct {
		what   string
		runs   gatRuns
		except RunID
		want   RunID
	}{
		{"a run of an older set", gatRuns{run(2, ingest.RunReceiving, 3)}, 0, 2},
		{"a run of the same set", gatRuns{run(2, ingest.RunReceiving, 5)}, 0, 0},
		{"a run of a set above", gatRuns{run(2, ingest.RunReceiving, 7)}, 0, 0},
		{"a run that waits for a person", gatRuns{run(2, ingest.RunAwaitingConfirmation, 3)}, 0, 0},
		{"a run that keeps no set", gatRuns{run(2, ingest.RunComputing, -1)}, 0, 2},
		{"the exception", gatRuns{run(2, ingest.RunReceiving, 3)}, 2, 0},
		{"the first listed of two", gatRuns{run(4, ingest.RunReceiving, 3), run(2, ingest.RunApplying, 1)}, 0, 4},
	}
	for _, c := range cases {
		got, err := RunBeforeMoveTo(context.Background(), c.runs, kg, target, c.except)
		if err != nil || got != c.want {
			t.Errorf("%s: %d %v, want %d", c.what, got, err, c.want)
		}
	}
}
