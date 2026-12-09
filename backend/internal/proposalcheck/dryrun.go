package proposalcheck

import (
	"fmt"
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// DryRun is what a change does, as far as the definitions can tell without running a KG: how many items it adds, modifies and
// removes, what it reaches, and the risk. It is what the declared intent of a proposal is set against (REQ-219).
type DryRun struct {
	Adds     int `json:"adds"`
	Modifies int `json:"modifies"`
	Removes  int `json:"removes"`
	// KGEffect is none when no change can change a result in the KG, else change.
	KGEffect string `json:"kg_effect"`
	// Types are the object types and link types the change makes or reaches.
	Types []string `json:"types"`
	Risk  Risk     `json:"risk"`
	// Candidate is what the candidate KG shows (computed from the records the KG keeps, ADR-0195); nil when the server cannot compute one.
	Candidate *Candidate `json:"candidate,omitempty"`
	// Queries are the saved queries the change may break (REQ-594).
	Queries []BrokenQuery `json:"queries"`
}

// DryRunOf makes the dry run of a risk and the entries it was computed from.
func DryRunOf(entries []definitions.BranchEntry, r Risk) DryRun {
	d := DryRun{KGEffect: definitions.KGEffectNone, Types: r.Types, Risk: r, Queries: []BrokenQuery{}}
	if r.KGEffect {
		d.KGEffect = definitions.KGEffectChange
	}
	for _, e := range entries {
		switch e.Op {
		case definitions.OpAdd:
			d.Adds++
		case definitions.OpModify:
			d.Modifies++
		case definitions.OpRemove:
			d.Removes++
		}
	}
	if d.Types == nil {
		d.Types = []string{}
	}
	return d
}

// Difference is one place where what was declared and what the dry run shows are not the same.
type Difference struct {
	Field    string `json:"field"`
	Declared string `json:"declared"`
	Observed string `json:"observed"`
	Message  string `json:"message"`
}

// IntentReport sets the declared intent against the dry run. When nothing was declared, Declared is false and there is nothing
// to compare; the approver then sees the dry run alone.
type IntentReport struct {
	Declared    bool         `json:"declared"`
	Matches     bool         `json:"matches"`
	Differences []Difference `json:"differences"`
}

// CompareIntent says where the dry run differs from what the author declared. Only what was declared is compared: a count that is
// left out, and a list of types that is empty, claim nothing.
func CompareIntent(in *definitions.Intent, d DryRun) IntentReport {
	rep := IntentReport{Declared: in != nil, Differences: []Difference{}}
	if in == nil {
		return rep
	}
	diff := func(field, declared, observed, msg string) {
		rep.Differences = append(rep.Differences, Difference{Field: field, Declared: declared, Observed: observed, Message: msg})
	}
	if in.KGEffect != "" && in.KGEffect != d.KGEffect {
		diff("kg_effect", in.KGEffect, d.KGEffect, fmt.Sprintf("declared that the effect on the KG is %q and the change shows %q", in.KGEffect, d.KGEffect))
	}
	for _, c := range []struct {
		field    string
		declared *int
		observed int
	}{{"adds", in.Adds, d.Adds}, {"modifies", in.Modifies, d.Modifies}, {"removes", in.Removes, d.Removes}} {
		if c.declared != nil && *c.declared != c.observed {
			diff(c.field, fmt.Sprint(*c.declared), fmt.Sprint(c.observed), fmt.Sprintf("declared %d item(s) of %s and the change has %d", *c.declared, c.field, c.observed))
		}
	}
	rep.Differences = append(rep.Differences, compareAffects(in.Affects, d.Types)...)
	rep.Differences = append(rep.Differences, deltaDiffs(in, d.Candidate)...)
	rep.Matches = len(rep.Differences) == 0
	return rep
}

// compareAffects says which declared types the change does not reach and which it reaches without their being declared.
func compareAffects(affects, reached []string) []Difference {
	if len(affects) == 0 {
		return nil
	}
	declared := slices.Clone(affects)
	sort.Strings(declared)
	var notReached, notDeclared []string
	for _, t := range declared {
		if !slices.Contains(reached, t) {
			notReached = append(notReached, t)
		}
	}
	for _, t := range reached {
		if !slices.Contains(declared, t) {
			notDeclared = append(notDeclared, t)
		}
	}
	var out []Difference
	if len(notReached) > 0 {
		out = append(out, Difference{Field: "affects", Declared: fmt.Sprint(notReached), Observed: "not reached", Message: "declared types that the change does not reach: " + fmt.Sprint(notReached)})
	}
	if len(notDeclared) > 0 {
		out = append(out, Difference{Field: "affects", Declared: "not declared", Observed: fmt.Sprint(notDeclared), Message: "types the change reaches that were not declared: " + fmt.Sprint(notDeclared)})
	}
	return out
}
