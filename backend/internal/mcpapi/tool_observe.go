package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_health and kg_quality (ADR-0232): the two predefined queries of the observability of the data, as tools. They ask the same use cases the REST routes
// the health list and queries:quality ask (kgread.Service.AskHealth, AskQuality), so what the caller may see is judged in the one place (kgread.ObserveScope, with the cap of
// the interface), and a caller whose grants cut the rows of a type is refused a count or a ratio of that type as REST refuses it (permission.not_in_scope, reason
// row_scope_aggregate). The limits of the account and the line of the read record are those of every tool: runLimited and logRead.

const (
	healthDescription  = "Read the health state of the sources, datasets, feeds, types and attributes of the KG, with the reasons, or of one resource with what is downstream of it."
	qualityDescription = "Read the quality numbers measured at each version of the KG (fill ratio, fact, assumed and unknown ratios, orphans, duplicates, conflicts, freshness) as series."
)

const (
	healthNextWhole  = "This is the whole answer. A state that is not healthy has its cause in cause_refs."
	healthNextCut    = "The list was cut at the limit. Narrow the call with resource_kinds or states, or name one resource."
	healthNextNoDown = "What is downstream was left out because the answer was too long. Call again with fewer items, or read the downstream of one resource."
	qualityNextWhole = "This is the whole answer. Each series is newest last; compare gives the change against the point before."
	qualityNextCut   = "The series were cut to fewer points to keep the answer short. Call again with limit, since, until or one resource to read more of one series."
)

const healthInput = `{"type":"object","properties":{` + kgProps + `,` +
	`"resource_kind":{"type":"string","description":"Kind of one resource to read with what is downstream of it. Comes with resource_id."},` +
	`"resource_id":{"type":"string","description":"Id of that resource."},` +
	`"resource_kinds":{"type":"array","items":{"type":"string"},"description":"Keep only the resources of these kinds."},` +
	`"states":{"type":"array","items":{"type":"string","enum":["healthy","degraded","failing","paused","unknown","affected_upstream"]},"description":"Keep only the resources in these states."},` +
	`"include":{"type":"array","items":{"type":"string","enum":["checks","downstream"]},"description":"downstream adds what is downstream of the one resource named."},` +
	`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The resources at most. Default 100."}` +
	`},"additionalProperties":false}`

const qualityInput = `{"type":"object","properties":{` + kgProps + `,` +
	`"metrics":{"type":"array","items":{"type":"string"},"description":"Names of the metrics to read; the closed list is in GET /v1/metrics."},` +
	`"resource_kind":{"type":"string","description":"Kind of one resource to read. Comes with resource_id."},` +
	`"resource_id":{"type":"string","description":"Id of that resource."},` +
	`"since":{"type":"string","description":"Only the points at or after this time (RFC 3339)."},` +
	`"until":{"type":"string","description":"Only the points before this time (RFC 3339)."},` +
	`"limit":{"type":"integer","minimum":1,"maximum":500,"description":"The points of each series at most, the newest kept. Default 50."},` +
	`"compare":{"type":"boolean","description":"Add the change between the newest point and the one before it."}` +
	`},"additionalProperties":false}`

const observeMetaProps = `"kg":{"type":"string"},"kg_alias":{"type":["string","null"]},"result_complete":{"type":"boolean"},"truncated":{"type":"boolean"},"returned":{"type":"integer"},` +
	`"some_hidden":{"type":"boolean"},"hidden_count":{"type":"integer"},"values_truncated":{"type":"boolean"},"summary":{"type":"object"}`

const observeMetaSchema = `{"type":"object","properties":{` + observeMetaProps + `},` +
	`"required":["kg","kg_alias","result_complete","truncated","returned","some_hidden","values_truncated"],"additionalProperties":false}`

// The data of kg_health is what REST gives (ADR-0253): the resources as a list, with the summary by state in meta, or, when one resource is asked for, that
// resource as one object. kg_quality is one object as REST gives it.
const healthDataSchema = `{"type":["array","object"],"items":{"type":"object"}}`

const qualityDataSchema = `{"type":"object","properties":{"measured":{"type":"array","items":{"type":"object"}},"series":{"type":"array","items":{"type":"object"}}},"required":["measured","series"]}`

func observeOutput(data string) json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"meta":` + observeMetaSchema + `,"next":{"type":"string"},"data":` + data + `},"required":["meta","next","data"],"additionalProperties":false}`)
}

// observeMeta is the meta of kg_health and kg_quality: whether the answer is whole, how many items it holds, and whether something was left out because the
// caller does not see it (the number only for a caller whose scope may be told, as REST says it).
type observeMeta struct {
	kgName
	ResultComplete  bool   `json:"result_complete"`
	Truncated       bool   `json:"truncated"`
	Returned        int    `json:"returned"`
	SomeHidden      bool   `json:"some_hidden"`
	HiddenCount     *int64 `json:"hidden_count,omitempty"`
	ValuesTruncated bool   `json:"values_truncated"`
	// Summary is the count of the resources by state, beside the list of kg_health (as REST gives it in meta); it is not there for one resource.
	Summary any `json:"summary,omitempty"`
}

// HealthTool is kg_health.
func HealthTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_health", Description: healthDescription, Kind: KindKGRead, Input: json.RawMessage(healthInput), Output: observeOutput(healthDataSchema),
		Run: func(ctx context.Context, c Call) Result { return runHealth(ctx, deps, c) }}
}

// QualityTool is kg_quality.
func QualityTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_quality", Description: qualityDescription, Kind: KindKGRead, Input: json.RawMessage(qualityInput), Output: observeOutput(qualityDataSchema),
		Run: func(ctx context.Context, c Call) Result { return runQuality(ctx, deps, c) }}
}

// observeBody writes the arguments that are left as the body of the question, with the limit it is asked with (0 leaves the limit to the use case).
func observeBody(obj map[string]json.RawMessage, limit int, extra map[string]json.RawMessage) *bytes.Reader {
	out := make(map[string]json.RawMessage, len(obj)+2)
	for k, v := range obj {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	if limit > 0 {
		out["limit"] = json.RawMessage(itoa(limit))
	}
	b, _ := json.Marshal(out)
	return bytes.NewReader(b)
}

// observeLimit is the limit the caller gave, or def; a limit that is not a whole number is left to the use case to refuse.
func observeLimit(obj map[string]json.RawMessage, def int) int {
	raw, ok := obj["limit"]
	if !ok {
		return def
	}
	var n int
	if json.Unmarshal(raw, &n) != nil || n < 1 {
		return 0
	}
	return n
}

func runHealth(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, "resource_kind", "resource_id", "resource_kinds", "states", "include", "limit")
	if p != nil {
		return Result{Problem: p}
	}
	kg, full, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	read := ReadNote{KG: kg}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	req := request(c, kg, "")
	one := stringArg(obj, "resource_kind") != ""
	// detail full is the same as asking for what is downstream of the one resource named
	down := one && (full || hasInclude(obj, "downstream"))
	limit := observeLimit(obj, 100)
	next := healthNextWhole
	var res kgread.Result[any]
	for {
		res, p = svc.AskHealth(ctx, req, observeBody(obj, limit, healthExtra(one, down)))
		if p != nil {
			return Result{Problem: p, Read: read}
		}
		if sizeOf(res.Data) <= deps.maxBytes() {
			break
		}
		if one {
			// what is downstream of one resource is the part that grows: leave it out and say so
			if !down {
				break
			}
			down, next = false, healthNextNoDown
			continue
		}
		if limit <= 1 {
			break
		}
		limit /= 2
	}
	returned := itemsOf(res.Data)
	res.Data, res.Meta = healthShape(res.Data, res.Meta)
	return observeResult(deps.kgName(ctx, kg), res, returned, next, healthNextCut, read)
}

// healthShape gives the data of a health answer as REST gives it: the list of the resources with the summary beside it in meta, or one resource as the data.
func healthShape(data any, meta map[string]any) (any, map[string]any) {
	m, ok := data.(map[string]any)
	if !ok {
		return data, meta
	}
	if one, ok := m["resource"]; ok {
		return one, meta
	}
	out := map[string]any{}
	for k, v := range meta {
		out[k] = v
	}
	if sum, ok := m["summary"]; ok {
		out["summary"] = sum
	}
	items := m["items"]
	if items == nil {
		items = []map[string]any{}
	}
	return items, out
}

// healthExtra is the "include" of the body of a health question about one resource: nothing, or what is downstream of it. Of a question about many, none.
func healthExtra(one, down bool) map[string]json.RawMessage {
	if !one {
		return nil
	}
	if down {
		return map[string]json.RawMessage{"include": json.RawMessage(`["downstream"]`)}
	}
	return map[string]json.RawMessage{"include": json.RawMessage(`[]`)}
}

func hasInclude(obj map[string]json.RawMessage, what string) bool {
	var in []string
	if json.Unmarshal(obj["include"], &in) != nil {
		return false
	}
	for _, s := range in {
		if s == what {
			return true
		}
	}
	return false
}

func runQuality(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, "metrics", "resource_kind", "resource_id", "since", "until", "limit", "compare")
	if p != nil {
		return Result{Problem: p}
	}
	kg, _, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	read := ReadNote{KG: kg}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	req := request(c, kg, "")
	limit := observeLimit(obj, 50)
	cut := false
	var res kgread.Result[any]
	for {
		res, p = svc.AskQuality(ctx, req, observeBody(obj, limit, nil))
		if p != nil {
			return Result{Problem: p, Read: read}
		}
		if sizeOf(res.Data) <= deps.maxBytes() || limit <= 1 {
			break
		}
		limit, cut = limit/2, true
	}
	out := observeResult(deps.kgName(ctx, kg), res, pointsOf(res.Data), qualityNextWhole, qualityNextCut, read)
	if cut {
		markCut(&out)
	}
	return out
}

// markCut says in the answer that the series were made shorter than asked.
func markCut(r *Result) {
	if e, ok := r.Structured.(envelope); ok {
		if m, ok := e.Meta.(observeMeta); ok {
			m.Truncated, m.ResultComplete = true, false
			e.Meta, e.Next = m, qualityNextCut
			r.Structured = e
			r.Read.Truncated = true
		}
	}
}

// observeResult is the answer of the two tools: the data of the use case made safe to read, and the meta that says what was left out.
func observeResult(kg kgName, res kgread.Result[any], returned int, next, nextCut string, read ReadNote) Result {
	safe, valuesCut, err := safeData(res.Data)
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	m := observeMeta{kgName: kg, Returned: returned, ValuesTruncated: valuesCut, ResultComplete: true, Summary: summaryOfMeta(res.Meta)}
	m.Truncated, _ = res.Meta["truncated"].(bool)
	m.SomeHidden, _ = res.Meta["some_hidden"].(bool)
	if _, ok := res.Meta["hidden_count"]; ok {
		n := int64Of(res.Meta["hidden_count"])
		m.HiddenCount = &n
	}
	if m.Truncated {
		m.ResultComplete, next = false, nextCut
	}
	// what was read is counted by the items the caller got, as the other tools count: it is what the limit of objects in the hour is spent on
	read.Count, read.Truncated = returned, m.Truncated
	return Result{Structured: envelope{Meta: m, Next: next, Data: safe}, Read: read}
}

// itemsOf is how many resources a health answer holds: its list, or 1 for one resource.
func itemsOf(data any) int {
	m, ok := data.(map[string]any)
	if !ok {
		return 0
	}
	if items, ok := m["items"].([]map[string]any); ok {
		return len(items)
	}
	if _, ok := m["resource"]; ok {
		return 1
	}
	return 0
}

// pointsOf is how many points a quality answer holds: the points the KG was measured at and the points of the series.
func pointsOf(data any) int {
	m, ok := data.(map[string]any)
	if !ok {
		return 0
	}
	n := 0
	if measured, ok := m["measured"].([]map[string]any); ok {
		n += len(measured)
	}
	if series, ok := m["series"].([]map[string]any); ok {
		for _, s := range series {
			if pts, ok := s["points"].([]map[string]any); ok {
				n += len(pts)
			}
		}
	}
	return n
}

// summaryOfMeta is the summary by state that rides beside a list of health (safe to read: it holds counts and names of states).
func summaryOfMeta(meta map[string]any) any {
	if sum, ok := meta["summary"]; ok {
		safe, _, err := safeData(sum)
		if err == nil {
			return safe
		}
	}
	return nil
}
