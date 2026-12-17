package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// readyAsk is how long the storage is given to answer a probe, and readyKeep how long an answer is kept: the route is open to anyone and a probe is asked often, so
// the storage is asked once for the calls of a moment (ADR-0252).
const (
	readyAsk  = 2 * time.Second
	readyKeep = time.Second
)

// errReadyTimeout is the answer of a storage that did not answer in readyAsk.
var errReadyTimeout = errors.New("the storage did not answer within " + readyAsk.String())

// readyCache is the last answer of the storage to a probe, and the probe that is out now. The driver of the database waits on its socket and does not look at the context
// of a call (a database that is stopped, or a server that accepts the connection and says nothing, holds a call for as long as the driver's own time allows, five seconds
// or the end of the server), so the probe is run on its own and the call waits for it only as long as readyAsk. One probe is out at a time: a storage that does not
// answer is asked once, not once for every call that comes while it is silent.
type readyCache struct {
	mu      sync.Mutex
	at      time.Time
	err     error
	running chan struct{} // closed when the probe that is out has answered; nil when none is
	late    bool          // a call has waited readyAsk for the probe that is out and given up: no other call waits for it
}

// storeReady asks the storage of the KGs whether it answers, as the answer of a moment ago when there is one, and gives up after readyAsk. A server without a store has
// nothing to ask.
func (s *Server) storeReady(ctx context.Context) error {
	v := s.view()
	if v == nil || v.read == nil {
		return nil
	}
	now := s.clock.Now()
	s.ready.mu.Lock()
	if !s.ready.at.IsZero() && now.Sub(s.ready.at) < readyKeep {
		err := s.ready.err
		s.ready.mu.Unlock()
		return err
	}
	if s.ready.running != nil && s.ready.late {
		s.ready.mu.Unlock()
		return errReadyTimeout // the probe that is out has had its time: it is not asked again, and not waited for again
	}
	if s.ready.running == nil {
		s.ready.running = make(chan struct{})
		go s.probeStore(v.read)
	}
	done := s.ready.running
	s.ready.mu.Unlock()
	wait, cancel := context.WithTimeout(ctx, readyAsk)
	defer cancel()
	select {
	case <-done:
		s.ready.mu.Lock()
		defer s.ready.mu.Unlock()
		return s.ready.err
	case <-wait.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.ready.mu.Lock()
		s.ready.late = s.ready.running == done
		s.ready.mu.Unlock()
		return errReadyTimeout
	}
}

// probeStore asks the storage and keeps the answer; it is the one probe that is out.
func (s *Server) probeStore(read interface{ StoreReady(context.Context) error }) {
	ctx, cancel := context.WithTimeout(context.Background(), readyAsk)
	err := read.StoreReady(ctx)
	cancel()
	s.ready.mu.Lock()
	done := s.ready.running
	s.ready.err, s.ready.at, s.ready.running, s.ready.late = err, s.clock.Now(), nil, false
	s.ready.mu.Unlock()
	close(done)
}

// healthLive says the process runs.
func (c *call) healthLive() {
	c.ok(map[string]any{"status": "live"}, nil)
}

// healthReady says the server takes work; it turns 503 while a shutdown drains.
func (c *call) healthReady() {
	if c.s.draining.Load() {
		c.fail("server.unavailable", map[string]any{"reason": "draining"})
		return
	}
	if err := c.s.storeReady(c.r.Context()); err != nil {
		c.s.log.Warn("the storage does not answer; the server is not ready", "error", kgread.PlainMessage(err), "trace_id", c.trace)
		c.fail("server.unavailable", map[string]any{"reason": "store_unreachable", "message": "the storage the server keeps the KGs in does not answer; it is asked again at the next call"})
		return
	}
	data := map[string]any{"status": "ready", "model_hash": c.v().lists.generation}
	if c.s.defs != nil {
		sum := c.s.defs.Summary()
		data["definitions"] = map[string]any{"held_set_no": sum.HeldNo, "head_followed": sum.HeadFollowed, "kgs_not_followed": sum.KGsNotFollowed}
	}
	if c.s.soloApproval {
		data["warnings"] = []map[string]any{{"code": "solo_approval_on", "message": "solo_approval is on: an author may approve their own definition changes; every such approval is marked in the audit"}}
	}
	c.ok(data, nil)
}

// healthStarted says start-up is finished.
func (c *call) healthStarted() {
	if !c.s.started.Load() {
		c.fail("server.unavailable", map[string]any{"reason": "starting"})
		return
	}
	c.ok(map[string]any{"status": "started", "version": c.s.version}, nil)
}

// contractDocument serves the OpenAPI document as it is, not in an envelope:
// tools read it as OpenAPI. The ETag is the hash of the bytes.
func (c *call) contractDocument() {
	data := contract.OpenAPI()
	if c.notModified(digestETag(data)) {
		return
	}
	c.w.Header().Set("Content-Type", "application/json")
	c.w.WriteHeader(http.StatusOK)
	_, _ = c.w.Write(data)
}

// problemDetail explains one error code: the address a problem's type points at.
func (c *call) problemDetail() {
	code := c.r.PathValue("code")
	for _, entry := range errorCodeEntries(c.s.defKinds) {
		if entry["code"] == code {
			c.ok(entry, nil)
			return
		}
	}
	c.notFound("problem", code)
}
