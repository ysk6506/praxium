package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// RebuildWatcher is what the service of the graph stores may also say: whether the whole copy of a KG runs on this server now, which is when it may be stopped.
type RebuildWatcher interface {
	RebuildRunning(kg graph.KGID) bool
}

// kgActions are the actions the caller may take on a KG next, the way the routes judge them: edit (the definitions), delete (the request to delete it), rekey (the move to
// the hash key of the installation) and graph_store_cancel (stop the whole copy that runs). Each says the role or the state that keeps the caller from it. The state is
// read by the same checks the routes make (KGAdmin.DeleteRefusal and RekeyRefusal), so a hint does not say yes to what the route refuses.
func (c *call) kgActions(kg graph.KG) []allowedAction {
	id := kg.ID.String()
	out := c.allowedActions("kg", id)
	if c.s.kgAdmin != nil {
		ctx := c.r.Context()
		out = append(out,
			c.abilityHint("delete", access.AbilityManageKGs, "kg", id, c.s.kgAdmin.DeleteRefusal(ctx, kg) == nil),
			c.abilityHint("rekey", access.AbilityManageKGs, "kg", id, c.s.kgAdmin.RekeyRefusal(ctx, kg) == nil))
	}
	if w, ok := c.s.graphs.(RebuildWatcher); ok {
		out = append(out, c.roleHint("graph_store_cancel", graphAdmins, w.RebuildRunning(kg.ID)))
	}
	return out
}
