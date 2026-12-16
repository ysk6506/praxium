package httpapi

import (
	"context"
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

// readyCache is the last answer of the storage to a probe.
type readyCache struct {
	mu  sync.Mutex
	at  time.Time
	err error
}

// storeReady asks the storage of the KGs whether it answers, as the answer of a moment ago when there is one. A server without a store has nothing to ask.
func (s *Server) storeReady(ctx context.Context) error {
	v := s.view()
	if v == nil || v.read == nil {
		return nil
	}
	now := s.clock.Now()
	s.ready.mu.Lock()
	defer s.ready.mu.Unlock()
	if !s.ready.at.IsZero() && now.Sub(s.ready.at) < readyKeep {
		return s.ready.err
	}
	ctx, cancel := context.WithTimeout(ctx, readyAsk)
	defer cancel()
	s.ready.err, s.ready.at = v.read.StoreReady(ctx), now
	return s.ready.err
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
