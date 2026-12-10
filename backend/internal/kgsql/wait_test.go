package kgsql

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// waitRig is the world of the reader with an executor of its own whose audit the test can read, on the real clock (a wait is a matter of time).
func waitRig(t *testing.T, maxWait time.Duration) (*rig, *Reader, *queryexec.MemoryAudit) {
	t.Helper()
	r := newRig(t, 3, 500)
	audit := queryexec.NewMemoryAudit(0)
	exec, err := queryexec.New(context.Background(), queryexec.Config{Pool: r.pool, Audit: audit, Clock: kernel.SystemClock{}})
	if err != nil {
		t.Fatal(err)
	}
	rd, err := New(Config{Exec: exec, Registry: r.reg, Resolve: Catalog(r.pool), Clock: kernel.SystemClock{}, MaxWait: maxWait})
	if err != nil {
		t.Fatal(err)
	}
	return r, rd, audit
}

func findAfter(seq int64, wait time.Duration) query.FindInput {
	return query.FindInput{Common: query.Common{KG: graph.MainAlias, Shape: query.ShapeItems, Limit: 1, MinSeq: seq, WaitTimeout: wait}}
}

// [REQ-222] [REQ-586]
// A wait for a change number is no read of the caller: the looks at the head of the KG go round the executor, so they write no line of the audit (a
// wait of seconds is not hundreds of lines) and the answer is the one of the read alone; the wait ends at the longest time the server allows, whatever
// wait_timeout the caller asked for (ADR-0209).
func TestAWaitForAChangeNumberWritesNoAuditLineAndEndsAtTheServerLimit(t *testing.T) {
	r, rd, audit := waitRig(t, 400*time.Millisecond)
	ctx := context.Background()
	if _, err := rd.Find(ctx, everything, findAfter(0, 0)); err != nil {
		t.Fatal(err)
	}
	plain := len(audit.Events())
	if plain == 0 {
		t.Fatal("a read is a line of the audit")
	}
	if _, err := rd.Find(ctx, everything, findAfter(r.head, time.Second)); err != nil {
		t.Fatalf("a change number that is readable: %v", err)
	}
	if got := len(audit.Events()); got != 2*plain {
		t.Errorf("a read that waited wrote %d lines, one without a wait wrote %d", got-plain, plain)
	}
	before := len(audit.Events())
	clock := kernel.SystemClock{}
	start := clock.Now()
	_, err := rd.Find(ctx, everything, findAfter(r.head+50, time.Hour))
	took := clock.Now().Sub(start)
	if kernel.CodeOf(err) != graph.CodeWaitTimeout {
		t.Fatalf("a change number that is never reached: %v", err)
	}
	if took < 300*time.Millisecond || took > 5*time.Second {
		t.Errorf("an hour was asked and the server limit is 400ms: it waited %v", took)
	}
	if got := len(audit.Events()); got != before {
		t.Errorf("about %d looks at the head were no read of the caller, yet %d lines were written", took/waitPoll, got-before)
	}
}

// [REQ-222]
// A wait ends at once when the request does: a caller that went away holds no wait for the time it asked.
func TestAWaitEndsWhenTheRequestEnds(t *testing.T) {
	r, rd, audit := waitRig(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(150*time.Millisecond, cancel)
	clock := kernel.SystemClock{}
	start := clock.Now()
	_, err := rd.Find(ctx, everything, findAfter(r.head+50, time.Minute))
	if took := clock.Now().Sub(start); !errors.Is(err, context.Canceled) || took > 3*time.Second {
		t.Fatalf("a request that ended: %v after %v", err, took)
	}
	if len(audit.Events()) != 0 {
		t.Errorf("no line for a wait that was cut: %d", len(audit.Events()))
	}
}
