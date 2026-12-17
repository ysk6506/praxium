package observe

import (
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The shapes the answers of the observability take, the same for the REST routes and the MCP tools (rest-api-resources-observability.md). Every list that may
// be empty is an empty list, never null.

func viewTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func viewText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func checksOf(in []Check) []Check {
	if in == nil {
		return []Check{}
	}
	return in
}

func causeList(in []CauseRef) []CauseRef {
	if in == nil {
		return []CauseRef{}
	}
	return in
}

// View is a health row as the API gives it.
func (h Health) View() map[string]any {
	out := map[string]any{"resource_kind": h.Kind, "resource_id": h.ID, "health_state": h.State, "own_state": h.Own, "checks": checksOf(h.Checks), "cause_refs": causeList(h.Causes),
		"since": viewTime(h.Since), "evaluated_at": viewTime(h.Evaluated), "definition_set": h.Set}
	if h.Own == Unknown {
		out["unknown_reason"] = UnknownReason
	}
	return out
}

// UnknownReason is why a resource is unknown (ADR-0238): no run has finished for it or for anything it is made of, and no check of a consumer has run, so there is
// nothing to judge it by. It is the one cause a health row can have for it; a run that failed gives a check of its own (lastRunChecks), not an unknown state.
const UnknownReason = "nothing was measured: no run has finished for this resource or for anything it is made of, and no check of a consumer has run"

// View is the health of one resource with what is downstream of it.
func (d HealthDetail) View() map[string]any {
	out := d.Row.View()
	down := d.Downstream
	if down == nil {
		down = []Ref{}
	}
	by := d.ByKind
	if by == nil {
		by = map[string]int{}
	}
	out["downstream"] = map[string]any{"count": len(down), "by_kind": by, "items": down}
	return out
}

// View is where an objective stands.
func (st Status) View() map[string]any {
	o := st.Objective
	out := map[string]any{"objective_id": o.ID, "target": o.Target, "kind": o.Kind, "threshold": o.Threshold, "severity": o.Severity,
		"period": viewText(o.Period), "allowed_miss": o.MissAllowed, "met": st.Met, "missed": st.Missed, "unknown": st.Unknown, "miss_ratio": st.MissRatio,
		"unknown_share": st.UnknownShare, "budget_left": st.BudgetLeft, "state": st.State, "latest": nil}
	if st.Latest != nil {
		out["latest"] = map[string]any{"at": viewTime(st.Latest.At), "outcome": st.Latest.Outcome, "observed": st.Latest.Observed}
	}
	return out
}

// View is a series of the quality of a KG.
func (s Series) View() map[string]any {
	pts := make([]map[string]any, 0, len(s.Points))
	for _, p := range s.Points {
		pts = append(pts, p.View())
	}
	out := map[string]any{"resource_kind": s.Kind, "resource_id": s.ID, "detail_key": viewText(s.Detail), "metric": s.Metric, "points": pts, "compare": nil}
	if s.Compare != nil {
		out["compare"] = map[string]any{"previous": s.Compare.Previous.View(), "delta": s.Compare.Delta}
	}
	return out
}

// View is one point of a series.
func (p Point) View() map[string]any {
	return map[string]any{"at": viewTime(p.At), "change_seq": p.Seq, "kg_version": viewText(p.Version), "value": p.Value, "numerator": p.Num, "denominator": p.Den}
}

// View is a point the KG was measured at.
func (m Measured) View() map[string]any {
	return map[string]any{"at": viewTime(m.At), "change_seq": m.Seq, "kg_version": viewText(m.Version)}
}

// View is a raw signal.
func (s Signal) View() map[string]any {
	return map[string]any{"resource_kind": s.Kind, "resource_id": s.ID, "detail_key": viewText(s.Detail), "metric": s.Metric, "window": s.Window, "at": viewTime(s.At),
		"value": s.Value, "numerator": s.Num, "denominator": s.Den, "run_id": runRef(s.Run), "definition_set": s.Set, "kg_version": viewText(s.Version), "change_seq": s.Seq}
}

// View is the metric as the catalog gives it.
func (m Metric) View() map[string]any {
	return map[string]any{"name": m.Name, "area": m.Area, "kind": m.Kind, "unit": m.Unit, "resource_kinds": m.Resources, "window": m.Window, "meaning": m.Meaning}
}

// HintView is the hint as the meta of an answer gives it.
func (h Hint) View() map[string]any {
	items := h.Items
	if items == nil {
		items = []HintItem{}
	}
	return map[string]any{"has_unhealthy_inputs": h.HasUnhealthyInputs, "worst_state": h.WorstState, "total": h.Total, "items": items}
}

// runRef is the id of a run as the API says it (R-000007), or nil for a signal that no run made.
func runRef(no int64) any {
	if no == 0 {
		return nil
	}
	return kernel.RunRef(no)
}
