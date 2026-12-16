package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A graph that holds another set of properties than the one that is copied now (ADR-0217). The set changes when a definition moves a property across the
// limit of the graph store (a sensitivity raised, a property added or taken out), and a change of the model changes no object, so the changes of the
// KG never bring the graph to it. The graph says what it holds in its meta node (copied_hash); the server compares that with what it would copy now when
// the definitions it holds change, and every read of the graph compares it again, so that a graph that holds a value the model no longer lets out is
// never read, and the copy does not wait for the next run of a source (which a first application held for review may not bring for days).

const (
	// graphRebuildRetry is the seconds a caller is told to wait when the graph it asks is made again: a whole copy of a big KG takes more, so it is a time to
	// ask again, not a time the copy ends.
	graphRebuildRetry = 15
	// kickEvery is the least time between two copies that reads start for one KG.
	kickEvery = 30 * time.Second
)

func (c *falkorCopy) setStale(kg graph.KGID, v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v {
		c.stale[kg] = true
		return
	}
	delete(c.stale, kg)
}

// isStale says whether the graph of a KG is known to hold another set than the one copied now.
func (c *falkorCopy) isStale(kg graph.KGID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stale[kg]
}

// copiedHashNow is the hash of the set of properties a copy into this place holds when it is made now.
func (c *falkorCopy) copiedHashNow(p falkorPlace) string {
	return falkorsink.CopiedHashOf(c.reg(), p.max)
}

// staleMeta says whether the meta node of a graph names another set than the one a copy into the place holds now. A graph of before the hash names none, which is
// another set.
func (c *falkorCopy) staleMeta(p falkorPlace, meta map[string]any) bool {
	have, _ := meta["copied_hash"].(string)
	return have != c.copiedHashNow(p)
}

// kick makes the whole copy of a KG start again at the call of a read that found its graph stale, at most once in kickEvery.
func (c *falkorCopy) kick(kg graph.KGID) {
	c.mu.Lock()
	now := c.clock.Now()
	if last, ok := c.kicked[kg]; ok && now.Sub(last) < kickEvery && now.After(last) {
		c.mu.Unlock()
		return
	}
	c.kicked[kg] = now
	c.mu.Unlock()
	c.rebuild(kg, true)
}

// reconcileLater is reconcile in the background, which the end of the server waits for.
func (c *falkorCopy) reconcileLater(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.reconcile(ctx)
	}()
}

// reconcile looks at the graph of every KG that is copied here and starts the whole copy of each that holds another set than the one copied now. It is
// called when the definitions the server holds change and when the server starts, and it needs no run of a source. It does not wait for the copies.
func (c *falkorCopy) reconcile(ctx context.Context) {
	kgs, err := c.kgs.ListKGs(ctx)
	if err != nil {
		c.warnReconcile("", err)
		return
	}
	for _, kg := range kgs {
		if ctx.Err() != nil {
			return
		}
		if err := c.reconcileOne(ctx, kg); err != nil {
			c.warnReconcile(kg.ID.String(), err)
		}
	}
}

func (c *falkorCopy) reconcileOne(ctx context.Context, kg graph.KG) error {
	p, ok, err := c.place(ctx, kg)
	if !ok || err != nil {
		return err
	}
	if c.isRunning(kg.ID) {
		// a whole copy runs: it began with the set of before (its graph has no meta node to compare), so another follows it
		c.rebuild(kg.ID, true)
		return nil
	}
	cfg, err := c.connection(ctx, p)
	if err != nil {
		return err
	}
	dctx, cancel := context.WithTimeout(ctx, graphTestLimit)
	defer cancel()
	cli, err := falkorsink.Dial(dctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = cli.Close() }()
	meta, found, err := cli.MetaRead(dctx, p.graph)
	if err != nil || !found {
		return err // no graph, or one that is loaded now: there is nothing to compare, and nothing a read could see
	}
	if c.staleMeta(p, meta) {
		c.setStale(kg.ID, true)
		c.rebuild(kg.ID, true)
	}
	return nil
}

func (c *falkorCopy) warnReconcile(kg string, err error) {
	if c.log != nil && ctxAlive(c.base) {
		c.log.Warn("praxium could not compare the graph of a KG with the set copied now", slog.String("kg", kg), slog.String("code", string(kernel.CodeOf(err))), slog.String("cause", ingest.CauseText(err)))
	}
}

func ctxAlive(ctx context.Context) bool { return ctx.Err() == nil }

// setCause keeps the cause of the try that just ended (ingest.CauseText) for the answer about the KG, or forgets it when the try went through.
func (c *falkorCopy) setCause(kg graph.KGID, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		delete(c.causes, kg)
		return
	}
	if c.causes == nil {
		c.causes = map[graph.KGID]string{}
	}
	c.causes[kg] = ingest.CauseText(err)
}

// causeOf is the cause of the last try of a KG when it failed in this process, empty otherwise.
func (c *falkorCopy) causeOf(kg graph.KGID) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.causes[kg]
}
