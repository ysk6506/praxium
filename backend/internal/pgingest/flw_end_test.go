package pgingest

import (
	"database/sql"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// How a run ends and how it is left (ADR-0129): a person who cancels a run ends it as canceled before its apply and between its chunks (the
// apply is abandoned), and not once the apply is complete; a server that lost the run writes nothing; a run waits at the gate of the KG
// without receiving again; a run taken over after the definitions changed fails; a run that changes nothing applies nothing.

// flwCancelAt is a cancel that is closed the n-th time the hook it gives is called.
func flwCancelAt(n int) (chan struct{}, func()) {
	ch := make(chan struct{})
	return ch, flwAtNth(n, func() { close(ch) })
}

// flwBefore runs the first capture of the parity steps to its end, so that the KG has what a later run is held to.
func flwBefore(t *testing.T) (*rdfSetup, *flwServer) {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, rclSourceA, dfiMappingRetire))
	v := flwServerOf(s, t, "server-a", nil)
	flwWhole(v, t, dfiParitySteps()[0], rdfT0)
	return s, v
}

// flwSecond is the time of the second capture.
var flwSecond = rdfT0.Add(13 * time.Hour)

// [REQ-990]
func TestFlwACanceledRunEndsAsCanceledBeforeItsApplyAndBetweenItsChunksAndGoesOnToItsEndOnceTheApplyIsComplete(t *testing.T) {
	cases := []struct {
		name  string
		arm   func(v *flwServer) <-chan struct{}
		ended ingest.RunStage
	}{
		{"in the identification", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(3)
			v.s.e.st.identSeen = func(*sql.Tx, string, string, []any) { hook() }
			return ch
		}, ingest.RunCanceled},
		{"before the apply", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(1)
			v.guard = &flwGuard{called: func(ingest.RunReport) { hook() }}
			return ch
		}, ingest.RunCanceled},
		{"between two chunks", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(1) // the second capture's apply has two chunks
			v.graph = &flwGraph{Store: v.s.e.pst, renewed: hook}
			return ch
		}, ingest.RunCanceled},
		{"after the last chunk", func(v *flwServer) <-chan struct{} {
			ch := make(chan struct{})
			chunks, renewals := 0, 0
			v.guard = &flwGuard{called: func(r ingest.RunReport) { chunks = r.Diff.Chunks }}
			v.graph = &flwGraph{Store: v.s.e.pst, renewed: func() {
				if renewals++; renewals == chunks {
					close(ch)
				}
			}}
			return ch
		}, ingest.RunSucceeded},
		{"in the cleaning", func(v *flwServer) <-chan struct{} {
			ch, hook := flwCancelAt(2)
			v.s.e.st.stlSeen = func(*sql.Tx, string, string, []any) { hook() }
			return ch
		}, ingest.RunSucceeded},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, v := flwBefore(t)
			before := flwHashText(flwHead(v, t))
			cancel := c.arm(v)
			v.clock.Set(flwSecond)
			l := flwOpen(v, t)
			res, err := flwFlowOf(v, dfiParitySteps()[1]).Run(s.e.ctx, l, cancel)
			flwWatchAll(s.e.st, nil)
			if err != nil || res.End.Stage != c.ended || flwStage(s, t, l.No) != c.ended {
				t.Fatalf("the run came out as %+v (%v), and its record is %s", res, err, flwStage(s, t, l.No))
			}
			if n := stlEmpty(s, t); n != 0 {
				t.Errorf("%d staged rows are left", n)
			}
			if c.ended == ingest.RunSucceeded {
				if got := flwHashText(flwHead(v, t)); got != flwFrozen[1] {
					t.Errorf("the KG of a run that went on to its end is %s", got)
				}
				return
			}
			if res.End.Code != string(ingest.CodeRunCanceled) || res.End.Class != "" {
				t.Errorf("a canceled run ends with %+v", res.End)
			}
			if got := flwHashText(flwHead(v, t)); got != before {
				t.Errorf("the KG of a canceled run is %s, and it was %s before", got, before)
			}
			// the source may run again, and that run is the one that was canceled had it not been
			v.guard, v.graph = nil, s.e.pst
			flwWhole(v, t, dfiParitySteps()[1], flwSecond)
			if got := flwHashText(flwHead(v, t)); got != flwFrozen[1] {
				t.Errorf("the KG of the run after the canceled one is %s", got)
			}
		})
	}
}
