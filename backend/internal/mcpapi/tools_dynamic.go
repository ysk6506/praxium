package mcpapi

import (
	"context"
	"sort"
)

// The tools of the saved queries and the limits of the account around every call.

// listTools gives the tools /mcp lists: the tools of the registry that read the KG, and the tool of every saved query that is offered, all in the
// order of their names. The saved queries are read each time, so the list changes when a definition does and in no other case (REQ-598): the
// same definitions give the same list, byte for byte, whoever asks.
func (h *Handler) listTools(ctx context.Context) ([]Tool, error) {
	out := h.reg.List(KindKGRead)
	if h.cfg.Queries == nil {
		return out, nil
	}
	saved, err := h.cfg.Queries.QueryTools(ctx)
	if err != nil {
		return nil, err
	}
	for _, q := range saved {
		out = append(out, SavedTool(h.deps, q))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// findTool finds the tool of a name: a tool of the registry, or the tool of a saved query.
func (h *Handler) findTool(ctx context.Context, name string) (Tool, bool, error) {
	if t, ok := h.reg.Get(KindKGRead, name); ok {
		return t, true, nil
	}
	if h.cfg.Queries == nil {
		return Tool{}, false, nil
	}
	q, ok, err := h.cfg.Queries.QueryTool(ctx, name)
	if err != nil || !ok {
		return Tool{}, false, err
	}
	return SavedTool(h.deps, q), true, nil
}

// runLimited runs a tool inside the limits of the account of the caller (REQ-513, REQ-519): a call over a limit is not made, and one that is made
// counts the objects it read.
func (h *Handler) runLimited(ctx context.Context, t Tool, c Call) Result {
	release, p := h.cfg.Limits.Enter(c.Subject.ID)
	if p != nil {
		return Result{Problem: p}
	}
	defer release()
	res := t.Run(ctx, c)
	h.cfg.Limits.Read(c.Subject.ID, res.Read.Count)
	return res
}
