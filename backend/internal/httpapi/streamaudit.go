package httpapi

import (
	"context"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
)

// The audit of the entrance of a stream (REQ-1303, ADR-0228). A sender of a stream posts every second or so, so a line for each request would be a line a
// second for each sender and dataset: more than any reader of the audit record can read, and the same line again and again. The entrance writes one line for
// each caller, source and dataset for each minute: how many requests it made, how many events they kept and how many were repeats, with the trace of the first
// and of the last request, which a reader follows to the log. A request that is refused (no right, a source that has not opened the push, a full buffer) is
// not a request that was taken in: it is answered with its own code and has no line, as before. The lines of the minute are written when the minute is over,
// by the next request of the same caller or by the tick of the server (streamAuditEvery), and the ones that are left when the server goes down are written
// before it does; a server that is killed loses the minute it was in, and the events it took are in the database all the same.

const streamAuditEvery = 10 * time.Second

type streamAuditKey struct{ actor, actorKind, source, dataset string }

type streamAuditMinute struct {
	minute                        time.Time
	last                          time.Time
	requests, accepted, duplicate int
	firstTrace, lastTrace         string
}

// streamAudits are the minutes of the callers that are not written yet.
type streamAudits struct {
	mu sync.Mutex
	by map[streamAuditKey]*streamAuditMinute
}

type streamAuditLine struct {
	key streamAuditKey
	m   streamAuditMinute
}

// note counts a request that was taken in, and gives the minute of the caller that it closed, if it did.
func (a *streamAudits) note(k streamAuditKey, now time.Time, trace string, accepted, duplicate int) (closed *streamAuditLine) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.by == nil {
		a.by = map[streamAuditKey]*streamAuditMinute{}
	}
	minute := now.UTC().Truncate(time.Minute)
	m := a.by[k]
	if m != nil && !m.minute.Equal(minute) {
		closed = &streamAuditLine{key: k, m: *m}
		m = nil
	}
	if m == nil {
		m = &streamAuditMinute{minute: minute, firstTrace: trace}
		a.by[k] = m
	}
	m.requests++
	m.accepted += accepted
	m.duplicate += duplicate
	m.last, m.lastTrace = now, trace
	return closed
}

// take gives the minutes that are over at the time (all of them when all is set).
func (a *streamAudits) take(now time.Time, all bool) []streamAuditLine {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []streamAuditLine
	for k, m := range a.by {
		if all || !m.minute.Add(time.Minute).After(now) {
			out = append(out, streamAuditLine{key: k, m: *m})
			delete(a.by, k)
		}
	}
	return out
}

// writeStreamAudit writes the line of a minute to the audit record and the log, as c.audit writes the line of a call.
func (s *Server) writeStreamAudit(l streamAuditLine, trace string) {
	attrs := []any{"source_id", l.key.source, "dataset_id", l.key.dataset, "requests", l.m.requests, "accepted", l.m.accepted, "duplicate", l.m.duplicate,
		"window_start", l.m.minute.Format(time.RFC3339), "last_at", l.m.last.UTC().Format(time.RFC3339), "last_trace_id", l.m.lastTrace}
	s.log.Info("audit", append([]any{"audit", true, "event", "stream_events_received", "actor", l.key.actor, "actor_kind", l.key.actorKind, "trace_id", l.m.firstTrace}, attrs...)...)
	if s.audits == nil {
		return
	}
	e := access.AuditEntry{At: l.m.last, Actor: l.key.actor, ActorKind: l.key.actorKind, Action: "stream_events_received", TargetKind: "source", TargetID: l.key.source,
		Outcome: access.OutcomeOK, TraceID: l.m.firstTrace, Detail: map[string]any{"dataset_id": l.key.dataset, "requests": l.m.requests, "accepted": l.m.accepted,
			"duplicate": l.m.duplicate, "window_start": l.m.minute.Format(time.RFC3339), "last_trace_id": l.m.lastTrace}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.audits.Append(ctx, e); err != nil {
		s.log.Error("the audit record could not be written", "event", "stream_events_received", "error", err.Error(), "trace_id", l.m.firstTrace)
	}
}

// auditStream counts a push that was taken in. The line of the minute before it, if there is one, is written now.
func (c *call) auditStream(source, dataset string, accepted, duplicate int) {
	k := streamAuditKey{c.subject.ID, string(c.subject.Kind), source, dataset}
	if closed := c.s.streamAudit.note(k, c.s.clock.Now(), c.trace, accepted, duplicate); closed != nil {
		c.s.writeStreamAudit(*closed, c.trace)
	}
}

// FlushStreamAudit writes the minutes of the entrance of a stream that are over; the server does it every few seconds, and the tests of a server run through
// Handler alone do it when they have moved the clock.
func (s *Server) FlushStreamAudit() {
	for _, l := range s.streamAudit.take(s.clock.Now(), true) {
		s.writeStreamAudit(l, "")
	}
}

func (s *Server) runStreamAudit(ctx context.Context) {
	t := time.NewTicker(streamAuditEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, l := range s.streamAudit.take(s.clock.Now(), false) {
			s.writeStreamAudit(l, "")
		}
	}
}
