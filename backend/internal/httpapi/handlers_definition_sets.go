package httpapi

import (
	"context"
	"strconv"
	"time"
)

// The history of the definition sets (ADR-0256): which sets the server has held, newest first, with where each came from. `praxium definitions history`
// reads the same thing from the data folder; this is the read of a running server, so that no one needs the server machine to see it. A set is not a
// secret: it holds the number, the hash, how it came about and who made it, and none of its items.

// DefinitionSetInfo is one set of the history. Restores is the set a restore brought back, 0 for a set of another origin.
type DefinitionSetInfo struct {
	No         int64
	Hash       string
	Origin     string
	ProposalID string
	CreatedBy  string
	CreatedAt  time.Time
	Message    string
	Restores   int64
}

// DefinitionSetHistory is what the service of the definition items gives besides the items: the newest sets, at most limit of them.
type DefinitionSetHistory interface {
	Sets(ctx context.Context, limit int) ([]DefinitionSetInfo, error)
}

// maxDefinitionSets is how many of the newest sets a read of the history looks at; a longer history says so in meta.result_complete (truncated, read_cap).
const maxDefinitionSets = 1000

func definitionSetRoutes() []routeSpec {
	return []routeSpec{get("/v1/definition-sets", reader, (*call).listDefinitionSets)}
}

func (c *call) listDefinitionSets() {
	svc, ok := c.itemsService()
	if !ok {
		return
	}
	history, ok := svc.(DefinitionSetHistory)
	if !ok {
		c.featureOff(featureIngest)
		return
	}
	sets, err := history.Sets(c.r.Context(), maxDefinitionSets+1)
	if err != nil {
		c.itemsError(err)
		return
	}
	d := &listDef{filters: map[string][]string{"origin": opsEqIn, "created_by": opsEqIn}, sorts: []string{"created_at", "set_no"}, defSort: []string{"-set_no"},
		times: []string{"created_at"}, outFields: []string{"created_at", "created_by", "hash", "message", "origin", "proposal_id", "restores", "set_no"}}
	if len(sets) > maxDefinitionSets {
		sets, d.cut = sets[:maxDefinitionSets], "read_cap"
	}
	for _, s := range sets {
		var proposal, restores any
		if s.ProposalID != "" {
			proposal = s.ProposalID
		}
		if s.Restores > 0 {
			restores = s.Restores
		}
		d.rows = append(d.rows, row{id: strconv.FormatInt(s.No, 10), vals: map[string]any{"origin": s.Origin, "created_by": s.CreatedBy, "created_at": stamp(s.CreatedAt), "set_no": int(s.No)},
			out: map[string]any{"set_no": s.No, "hash": s.Hash, "origin": s.Origin, "proposal_id": proposal, "created_by": s.CreatedBy, "created_at": timeText(s.CreatedAt),
				"message": s.Message, "restores": restores}})
	}
	c.serveList(d, "definition-sets", bodyETag, nil)
}
