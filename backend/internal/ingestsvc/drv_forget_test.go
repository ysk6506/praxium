package ingestsvc_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// A run that is confirmed at once, before the goroutine that brought it to its review is over, is driven by the service like any other. Every helper and type
// they add starts with drv.

// drvStore says when the service looked whether a cancel was asked.
type drvStore struct {
	ingestsvc.Store
	looked chan int64
}

func (s drvStore) CancelAsked(ctx context.Context, no int64) (bool, error) {
	asked, err := s.Store.CancelAsked(ctx, no)
	select {
	case s.looked <- no:
	default:
	}
	return asked, err
}

// drvSources says when what a run read by is closed, once it is armed.
type drvSources struct {
	ingestsvc.Sources
	armed  *atomic.Bool
	closed chan struct{}
}

func (s drvSources) Begin(ctx context.Context) (ingestsvc.Setup, error) {
	u, err := s.Sources.Begin(ctx)
	return drvSetup{Setup: u, of: s}, err
}

type drvSetup struct {
	ingestsvc.Setup
	of drvSources
}

func (u drvSetup) Close() error {
	if u.of.armed.Load() {
		select {
		case u.of.closed <- struct{}{}:
		default:
		}
	}
	return u.Setup.Close()
}

// drvConfirmedAtOnce starts a run that waits for its review and confirms it from within the report of the pause, that is, before the goroutine that paused it
// is over. It gives the service and the run once that goroutine has let go of what it read by, with the confirmed run held before its first step until the case
// calls go. The service looks for a cancel in the record only when a run begins to be driven (Poll), so that afterwards a cancel reaches the run only as the
// service tells it of the run it drives.
func drvConfirmedAtOnce(t *testing.T) (e *svcEnv, s *ingestsvc.Service, no int64, goOn func()) {
	t.Helper()
	e = svcOpen(t)
	e.svcDefineSmall("src_s")
	looked := make(chan int64, 16)
	closed := make(chan struct{}, 1)
	entered, release := make(chan struct{}), make(chan struct{})
	armed := &atomic.Bool{}
	var drives atomic.Int32
	var confirmed atomic.Bool
	var confirmErr atomic.Value
	s, _ = e.svcService("srv-a", func(c *ingestsvc.Config) {
		c.Poll = time.Hour
		c.Store = drvStore{Store: c.Store, looked: looked}
		c.Sources = drvSources{Sources: c.Sources, armed: armed, closed: closed}
		c.Guards = func([]string) ingest.Guard { // asked in the goroutine that drives, before the run is taken further
			if drives.Add(1) == 2 {
				close(entered)
				<-release
			}
			return nil
		}
		report := c.Done
		c.Done = func(no int64, res ingest.FlowResult, err error) {
			if res.Left == ingest.LeftAwaiting && confirmed.CompareAndSwap(false, true) {
				if cerr := s.Confirm(e.ctx, no); cerr != nil {
					confirmErr.Store(cerr)
				}
				armed.Store(true)
			}
			report(no, res, err)
		}
	})
	var once atomic.Bool
	goOn = func() {
		if once.CompareAndSwap(false, true) {
			close(release)
		}
	}
	t.Cleanup(goOn) // before the cleanup of the service, which waits for its goroutines
	no, err := s.StartApply(e.ctx, "svc", "src_s", nil, ingest.ApplyAfterConfirmation)
	if err != nil {
		t.Fatal(err)
	}
	hang := time.After(30 * time.Second)
	for _, step := range []<-chan struct{}{entered, closed} {
		select {
		case <-step:
		case <-hang:
			t.Fatalf("the confirmed run did not begin or the run before it did not end: %v", confirmErr.Load())
		}
	}
	for range 2 { // the look of each of the two goroutines that drove the run
		select {
		case <-looked:
		case <-hang:
			t.Fatal("the service did not look for a cancel")
		}
	}
	return e, s, no, goOn
}

// drvEnd is how the confirmed run came out, past the report of its pause.
func (e *svcEnv) drvEnd(no int64) svcDone {
	e.t.Helper()
	d := e.svcAwait(no)
	if d.res.Left == ingest.LeftAwaiting {
		d = e.svcAwait(no)
	}
	return d
}

// [REQ-713]
// A cancel of a run the server drives is told to its runner at once, also when the run was confirmed before the goroutine that brought it to its review was
// over.
func TestDrvACancelReachesARunThatWasConfirmedAtOnce(t *testing.T) {
	e, s, no, goOn := drvConfirmedAtOnce(t)
	if err := s.Cancel(e.ctx, no); err != nil {
		t.Fatal(err)
	}
	goOn()
	if d := e.drvEnd(no); d.res.End.Stage != ingest.RunCanceled || d.res.End.Code != string(ingest.CodeRunCanceled) {
		t.Fatalf("the canceled run came out as %+v: %v", d.res, d.err)
	}
}

// [REQ-714] [REQ-1424]
// A run the server drives is not taken over again by the same server, also when it was confirmed before the goroutine that brought it to its review was over: a
// second goroutine would take the lease of the run from the first.
func TestDrvARunThatWasConfirmedAtOnceIsNotTakenOverByItsOwnServer(t *testing.T) {
	e, s, no, goOn := drvConfirmedAtOnce(t)
	if taken, err := s.TakeOver(e.ctx); err != nil || len(taken) != 0 {
		t.Errorf("the run the service drives was taken over again: %v %v", taken, err)
	}
	goOn()
	if d := e.drvEnd(no); d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the confirmed run came out as %+v: %v", d.res, d.err)
	}
}
