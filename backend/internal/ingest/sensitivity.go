package ingest

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// The sensitivity of the columns goes with the values (ADR-0008, REQ-173; ingestion.md 8.5): the column of a dataset has the
// sensitivity it says, a column a refinement makes has the highest of the columns it was made from, and an attribute is never less
// sensitive than the column it reads unless the mapping says why (AttrMap.LowerSensitivity) and the admin approves.

var sensitivityNames = []string{string(model.SensitivityOpen), string(model.SensitivityRestricted), string(model.SensitivityConfidential)}

// colSens is the sensitivity of the columns of a dataset or a refinement by name; a column that is not in it is open.
type colSens map[string]model.Sensitivity

func (m colSens) of(name string) model.Sensitivity {
	if s, ok := m[name]; ok {
		return s
	}
	return model.SensitivityOpen
}

// highest is the most sensitive of the columns.
func (m colSens) highest(names ...string) model.Sensitivity {
	out := model.SensitivityOpen
	for _, n := range names {
		if s := m.of(n); s.Rank() > out.Rank() {
			out = s
		}
	}
	return out
}

// datasetSens is the sensitivity of the columns of a dataset.
func datasetSens(d Dataset) colSens {
	out := colSens{}
	for _, c := range d.Columns {
		if s := model.Sensitivity(c.Sensitivity); s.Valid() {
			out[c.Name] = s
		}
	}
	return out
}

// refineSens is the sensitivity of the columns a refinement gives, from those of its input: the columns an operation makes take
// the highest sensitivity of the columns it reads, a column an operation keeps or rewrites keeps its own, and a renamed one takes
// its sensitivity to the new name.
func refineSens(r Refinement, in colSens) colSens {
	cur := colSens{}
	for k, v := range in {
		cur[k] = v
	}
	for _, op := range r.Ops {
		switch op.Op {
		case OpSplitColumn, OpRegexExtract, OpLookupReplace:
			for _, n := range op.Into {
				cur[n] = cur.of(op.Column)
			}
		case OpConcat:
			for _, n := range op.Into {
				cur[n] = cur.highest(op.Columns...)
			}
		case OpSelectRename:
			cur = renameSens(op, cur)
		}
	}
	return cur
}

// renameSens is the columns select_rename keeps, under the names it gives them, each with its sensitivity.
func renameSens(op Op, cur colSens) colSens {
	kept := op.Columns
	if len(kept) == 0 {
		for k := range cur {
			kept = append(kept, k)
		}
	}
	next := colSens{}
	for _, n := range kept {
		to := n
		if r, ok := op.Rename[n]; ok {
			to = r
		}
		next[to] = cur.of(n)
	}
	return next
}

// MappingLowersSensitivity tells whether a mapping (the JSON body of the item) asks to let an attribute be less sensitive than its
// column. The approval of a change that has one is the admin's alone.
func MappingLowersSensitivity(body []byte) bool {
	var m Mapping
	if err := json.Unmarshal(body, &m); err != nil {
		return false
	}
	return slices.ContainsFunc(m.Feeds, func(f Feed) bool {
		return slices.ContainsFunc(f.Attributes, func(a AttrMap) bool { return strings.TrimSpace(a.LowerSensitivity) != "" })
	})
}
