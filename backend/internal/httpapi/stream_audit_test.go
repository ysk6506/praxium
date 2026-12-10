package httpapi_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The audit of the entrance of a stream is one line for each caller, source and dataset for each minute (REQ-1303, ADR-0228). Every name starts with saud.

type saudEnv struct {
	*irEnv
	clock *kernel.ManualClock
	audit *access.MemoryAuditLog
}

func saudServer(t *testing.T) (*stfFake, *saudEnv) {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	f := &stfFake{irFake: irNewFake()}
	clock := kernel.NewManualClock(irStart)
	audit := access.NewMemoryAuditLog(0, clock.Now)
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: []access.Role{access.RoleIngester}}, Ingest: f, Audit: audit,
		Clock: clock, IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return f, &saudEnv{irEnv: &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}, clock: clock, audit: audit}
}

func (e *saudEnv) lines() []access.AuditEntry {
	e.t.Helper()
	out, err := e.audit.Query(context.Background(), access.AuditQuery{Action: "stream_events_received"})
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

// [REQ-1303]
// A sender that posts every second leaves one audit line for each minute (the first is at the second 5 of its minute, so 55 requests), with how many requests it made and how many events they kept and passed over; the line is
// written when the minute is over, by the next request of the sender or by the flush the server makes when it goes down, and a request that was refused leaves none.
func TestSaudAMinuteOfPushesIsOneAuditLine(t *testing.T) {
	_, e := saudServer(t)
	for i := 0; i < 60; i++ {
		if r := e.stfPush(stfArray, "application/json"); r.status != http.StatusAccepted {
			t.Fatalf("push %d: %d %s", i, r.status, r.body)
		}
		e.clock.Advance(time.Second)
	}
	// the sixty requests of the first minute are written by the request that begins the next one
	got := e.lines()
	if len(got) != 1 {
		t.Fatalf("a minute of pushes is one line, not %d", len(got))
	}
	l := got[0]
	if l.TargetKind != "source" || l.TargetID != "src_inventory" || l.Outcome != access.OutcomeOK || l.Detail["dataset_id"] != "ds_power" || l.Detail["requests"] != 55 ||
		l.Detail["accepted"] != 55 || l.Detail["duplicate"] != 55 || l.TraceID == "" || l.Detail["last_trace_id"] == "" {
		t.Fatalf("the line of the minute: %+v", l)
	}
	// the push that began the minute is counted in its own line, which a flush writes
	e.server.FlushStreamAudit()
	if got = e.lines(); len(got) != 2 || got[0].Detail["requests"] != 5 {
		t.Fatalf("the minute that was left is written by the flush: %+v", got)
	}
	// a caller that is refused makes no line
	f2, e2 := saudServer(t)
	f2.err = &ingestsvc.StreamFullError{RetryAfter: 7 * time.Second, Which: "source"}
	if r := e2.stfPush(stfArray, "application/json"); r.status != http.StatusTooManyRequests {
		t.Fatalf("a full buffer: %d", r.status)
	}
	e2.server.FlushStreamAudit()
	if got := e2.lines(); len(got) != 0 {
		t.Fatalf("a push that was not taken in leaves no line: %+v", got)
	}
}

// [REQ-1303] [REQ-1304]
// A sender that posts once a second for ten minutes (600 requests) leaves one line for each minute it was in, not one for each request.
func TestSaudTenMinutesOfPushesAreElevenLinesNotSixHundred(t *testing.T) {
	_, e := saudServer(t)
	for i := 0; i < 600; i++ {
		if r := e.stfPush(stfArray, "application/json"); r.status != http.StatusAccepted {
			t.Fatalf("push %d: %d", i, r.status)
		}
		e.clock.Advance(time.Second)
	}
	e.server.FlushStreamAudit()
	lines, requests := e.lines(), 0
	for _, l := range lines {
		requests += l.Detail["requests"].(int)
	}
	t.Logf("600 requests in ten minutes: %d audit lines", len(lines))
	if len(lines) != 11 || requests != 600 {
		t.Fatalf("%d lines for %d requests", len(lines), requests)
	}
}
