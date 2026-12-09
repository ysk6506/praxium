package observe

import "sort"

// The hint on an answer (REQ-187, data-observability.md 11): when the types and attributes an answer was read from are made of data that is late, broken or
// held, the answer says so, so that a reader can tell a value that is old from one that is not.

// The most items a hint carries, and how many a brief one does.
const (
	MaxHintItems   = 20
	BriefHintItems = 3
)

// Read names a type an answer was read from and the attributes of it it used.
type Read struct {
	Type       string
	Attributes []string
}

// HintItem is one resource of the hint with its state and the root cause that is the end of the way up.
type HintItem struct {
	Kind  string    `json:"resource_kind"`
	ID    string    `json:"resource_id"`
	State string    `json:"health_state"`
	Cause *CauseRef `json:"cause"`
}

// Hint is the hint of an answer: whether an input is unhealthy, the worst state among the inputs, how many are not healthy and, up to a bound, which.
type Hint struct {
	HasUnhealthyInputs bool       `json:"has_unhealthy_inputs"`
	WorstState         string     `json:"worst_state"`
	Total              int        `json:"total"`
	Items              []HintItem `json:"items,omitempty"`
}

func severity(state string) int {
	switch state {
	case Failing:
		return 5
	case Degraded:
		return 4
	case AffectedUpstream:
		return 3
	case Unknown:
		return 2
	case Paused:
		return 1
	}
	return 0
}

// HintOf makes the hint from the stored health of a KG and what the answer read. An input with no row is not counted: nothing is known of it.
func HintOf(rows []Health, reads []Read, brief bool) Hint {
	c := &hintMaker{by: make(map[[2]string]Health, len(rows)), seen: map[[2]string]bool{}, h: Hint{WorstState: Unknown}}
	for _, r := range rows {
		c.by[[2]string{r.Kind, r.ID}] = r
	}
	for _, rd := range reads {
		c.look(ResObjectType, rd.Type)
		for _, a := range rd.Attributes {
			c.look(ResAttribute, rd.Type+"."+a)
		}
	}
	sort.SliceStable(c.items, func(i, j int) bool {
		if si, sj := severity(c.items[i].State), severity(c.items[j].State); si != sj {
			return si > sj
		}
		if c.items[i].Kind != c.items[j].Kind {
			return c.items[i].Kind < c.items[j].Kind
		}
		return c.items[i].ID < c.items[j].ID
	})
	c.h.Total = len(c.items)
	c.h.HasUnhealthyInputs = len(c.items) > 0
	limit := MaxHintItems
	if brief {
		limit = BriefHintItems
	}
	if len(c.items) > limit {
		c.items = c.items[:limit]
	}
	c.h.Items = c.items
	return c.h
}

// hintMaker is the hint being made: the worst state of what was read and the items that are not well.
type hintMaker struct {
	by    map[[2]string]Health
	seen  map[[2]string]bool
	known bool
	h     Hint
	items []HintItem
}

// look counts one input that the answer read, once.
func (c *hintMaker) look(kind, id string) {
	k := [2]string{kind, id}
	r, ok := c.by[k]
	if !ok || c.seen[k] {
		return
	}
	c.seen[k] = true
	if !c.known || severity(r.State) > severity(c.h.WorstState) {
		c.h.WorstState = r.State
	}
	c.known = true
	if r.State != Failing && r.State != Degraded && r.State != AffectedUpstream {
		return
	}
	it := HintItem{Kind: kind, ID: id, State: r.State}
	if len(r.Causes) > 0 {
		cause := r.Causes[0]
		it.Cause = &cause
	}
	c.items = append(c.items, it)
}
