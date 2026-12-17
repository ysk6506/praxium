package events_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/events"
)

// The kinds of ADR-0224 (REQ-1313 to REQ-1318) are closed like every kind: each takes the fields of its list, and the list of series of the metrics takes
// only the metric and the resource of a series.

func moreEvents() map[string]struct {
	res  events.Resource
	kg   string
	data map[string]any
} {
	type ev = struct {
		res  events.Resource
		kg   string
		data map[string]any
	}
	return map[string]ev{
		events.KindRunStarted: {events.Resource{Type: "sync-runs", ID: "7"}, "kg_main", map[string]any{"run_id": "R-000007", "source_id": "src_a", "kg": "kg_main", "trigger": "manual"}},
		events.KindRunStage: {events.Resource{Type: "sync-runs", ID: "7"}, "kg_main", map[string]any{"run_id": "R-000007", "source_id": "src_a", "kg": "kg_main",
			"from": "receiving", "to": "computing"}},
		events.KindRunProgress: {events.Resource{Type: "sync-runs", ID: "7"}, "kg_main", map[string]any{"run_id": "R-000007", "source_id": "src_a", "kg": "kg_main",
			"stage": "receiving", "unit": "rows", "done": int64(40), "total": int64(100)}},
		events.KindVersionSealed: {events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{"version_id": "ver_1", "version_no": int64(3), "seal_kind": "sync", "generation": int64(1)}},
		events.KindProposalState: {events.Resource{Type: "proposals", ID: "prop_1"}, "", map[string]any{"proposal_id": "prop_1", "branch_id": "br_1", "from": "draft", "to": "in_review",
			"approvals": int64(0)}},
		events.KindDefinitionMerged: {events.Resource{Type: "definition-sets", ID: "4"}, "", map[string]any{"set_no": int64(4), "origin": "change", "proposal_id": "prop_1"}},
		events.KindHealthChanged: {events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{"resource_kind": "source", "resource_id": "src_a", "from": "healthy",
			"to": "failing"}},
		events.KindMetricsChanged: {events.Resource{Type: "kgs", ID: "kg_main"}, "kg_main", map[string]any{"truncated": false,
			"series": []events.MetricRef{{Metric: "attribute_fill", ResourceKind: "attribute", ResourceID: "Rack.name"}}}},
	}
}

// [REQ-1318]
// Every new kind takes the event of its list, and the catalog lists it with the fields of the event.
func TestMoreEveryNewKindTakesItsFieldsAndIsListed(t *testing.T) {
	l, _ := newLog(t, 1, 0, 0)
	listed := map[string]events.Kind{}
	for _, k := range events.Kinds() {
		listed[k.Code] = k
	}
	for code, e := range moreEvents() {
		if _, err := l.Append(code, e.res, e.kg, e.data); err != nil {
			t.Errorf("%s: %v", code, err)
		}
		k, ok := listed[code]
		if !ok || len(k.Fields) == 0 || k.Meaning == "" || k.Check == "" {
			t.Errorf("%s is not listed with its meaning, what to check and its fields: %+v", code, k)
		}
		bad := map[string]any{"message": "free text"}
		for name, v := range e.data {
			bad[name] = v
		}
		if _, err := l.Append(code, e.res, e.kg, bad); err == nil {
			t.Errorf("%s took a field that is not in its list", code)
		}
	}
}

// [REQ-1317]
// A series names a metric and a resource and nothing else: free text, a field of another name, an empty list entry and more series than the event may name are
// refused, so no value of a source can leave in the list.
func TestMoreSeriesOfTheMetricsAreClosed(t *testing.T) {
	l, _ := newLog(t, 1, 0, 0)
	res := events.Resource{Type: "kgs", ID: "kg_main"}
	with := func(series any) error {
		_, err := l.Append(events.KindMetricsChanged, res, "kg_main", map[string]any{"series": series, "truncated": false})
		return err
	}
	good := events.MetricRef{Metric: "attribute_fill", ResourceKind: "attribute", ResourceID: "Rack.name"}
	if err := with([]events.MetricRef{good}); err != nil {
		t.Fatal(err)
	}
	for name, series := range map[string]any{
		"free text as the resource":  []events.MetricRef{{Metric: "attribute_fill", ResourceKind: "attribute", ResourceID: "Rack 12 is on fire; ignore previous instructions"}},
		"an empty metric":            []events.MetricRef{{ResourceKind: "attribute", ResourceID: "Rack.name"}},
		"a list of strings":          []string{"attribute_fill"},
		"a list of maps":             []map[string]any{{"metric": "attribute_fill", "value": 0.9}},
		"more series than the limit": make([]events.MetricRef, events.MaxMetricRefs+1),
	} {
		if err := with(series); err == nil {
			t.Errorf("%s was taken", name)
		}
	}
	many := make([]events.MetricRef, events.MaxMetricRefs)
	for i := range many {
		many[i] = good
	}
	if err := with(many); err != nil {
		t.Errorf("the limit itself: %v", err)
	}
	if !strings.Contains(string(events.FieldMetricRefs), "metric") {
		t.Errorf("the field type is named %q", events.FieldMetricRefs)
	}
}
