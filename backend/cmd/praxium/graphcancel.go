package main

import (
	"context"
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Stopping a whole copy of a KG into a graph store that runs now (ADR-0254): the copy is given a context of its own that the stop ends. What the copy had
// written stays in the graph, which is then not what the KG holds, so the state of the copy says it failed with falkordb_canceled and the graph is not what the KG holds
// until a copy goes through.

// codeCopyCanceled is the code the state of a copy has after it was stopped.
const codeCopyCanceled = "falkordb_canceled"

// cancelable gives the copy of a KG the context that a stop ends, and the function that lets it go.
func (c *falkorCopy) cancelable(kg graph.KGID) (context.Context, func()) {
	ctx, cancel := context.WithCancel(c.base)
	c.mu.Lock()
	if c.cancels == nil {
		c.cancels = map[graph.KGID]context.CancelFunc{}
	}
	c.cancels[kg] = cancel
	c.mu.Unlock()
	return ctx, func() {
		c.mu.Lock()
		delete(c.cancels, kg)
		c.mu.Unlock()
		cancel()
	}
}

// stop ends the whole copy of the KG that runs on this server and drops the copy that was asked to follow it; false when none runs.
func (c *falkorCopy) stop(kg graph.KGID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	cancel, ok := c.cancels[kg]
	if !ok {
		return false
	}
	delete(c.redo, kg)
	cancel()
	return true
}

// stoppable says whether the whole copy of the KG runs on this server now, which is when it is stopped.
func (c *falkorCopy) stoppable(kg graph.KGID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.cancels[kg]
	return ok
}

// keepCanceled keeps in the state of the KG that its copy was stopped, with the cursor of the last copy as it was.
func (c *falkorCopy) keepCanceled(kg graph.KG) {
	ctx := context.WithoutCancel(c.base)
	p, ok, err := c.place(ctx, kg)
	if !ok || err != nil {
		return
	}
	st, _, _ := c.keeper.ExportState(ctx, kg.ID, p.key)
	st.OK, st.Code, st.Cause, st.Graph, st.At = false, codeCopyCanceled, "", p.graph, c.clock.Now().UTC()
	if err := c.keeper.KeepExport(ctx, kg.ID, p.key, st); err != nil && c.log != nil {
		c.log.Warn("praxium could not keep that the copy of a KG into FalkorDB was stopped", slog.String("kg", kg.ID.String()), slog.String("cause", ingest.CauseText(err)))
	}
}

// RebuildRunning says whether the whole copy of the KG runs on this server now (and CancelRebuild may stop it).
func (g *graphDesk) RebuildRunning(kg graph.KGID) bool { return g.cp != nil && g.cp.stoppable(kg) }

// CancelRebuild stops the whole copy of a KG that runs now.
func (g *graphDesk) CancelRebuild(ctx context.Context, ref string) (graph.KG, error) {
	kg, err := g.kg(ctx, ref, false)
	if err != nil {
		return graph.KG{}, err
	}
	if !g.cp.stop(kg.ID) {
		return graph.KG{}, kernel.Errorf(kernel.CodeConflict, "the KG %s is not copied into a graph store now, so there is nothing to stop", kg.Name)
	}
	return kg, nil
}

// drop removes the graph of a KG from the graph store it is copied into, and says its name; a KG that is copied nowhere has none (the name is empty).
func (c *falkorCopy) drop(ctx context.Context, kg graph.KG) (string, error) {
	p, ok, err := c.place(ctx, kg)
	if !ok || err != nil {
		return "", err
	}
	defer c.lock(kg.ID)()
	cfg, err := c.connection(ctx, p)
	if err != nil {
		return p.graph, err
	}
	run, err := falkorsink.Dial(ctx, cfg)
	if err != nil {
		return p.graph, err
	}
	defer func() { _ = run.Close() }()
	return p.graph, run.DeleteGraph(ctx, p.graph)
}
