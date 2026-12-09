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
	by := make(map[[2]string]Health, len(rows))
	for _, r := range rows {
		by[[2]string{r.Kind, r.ID}] = r
	}
	h := Hint{WorstState: Unknown}
	known := false
	seen := map[[2]string]bool{}
	var items []HintItem
	look := func(kind, id string) {
		k := [2]string{kind, id}
		r, ok := by[k]
		if !ok || seen[k] {
			return
		}
		seen[k] = true
		if !known || severity(r.State) > severity(h.WorstState) {
			h.WorstState = r.State
		}
		known = true
		if r.State != Failing && r.State != Degraded && r.State != AffectedUpstream {
			return
		}
		it := HintItem{Kind: kind, ID: id, State: r.State}
		if len(r.Causes) > 0 {
			c := r.Causes[0]
			it.Cause = &c
		}
		items = append(items, it)
	}
	for _, rd := range reads {
		look(ResObjectType, rd.Type)
		for _, a := range rd.Attributes {
			look(ResAttribute, rd.Type+"."+a)
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if si, sj := severity(items[i].State), severity(items[j].State); si != sj {
			return si > sj
		}
		if items[i].Kind != items[j].Kind {
			return items[i].Kind < items[j].Kind
		}
		return items[i].ID < items[j].ID
	})
	h.Total = len(items)
	h.HasUnhealthyInputs = len(items) > 0
	limit := MaxHintItems
	if brief {
		limit = BriefHintItems
	}
	if len(items) > limit {
		items = items[:limit]
	}
	h.Items = items
	return h
}
