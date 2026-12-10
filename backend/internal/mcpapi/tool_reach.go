package mcpapi

import (
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_reachable: the objects that can be reached from one object by following named links, found by the graph function of the query executor
// (REQ-589, REQ-596). The product does not say what a link means for the search: the caller names the link types.

const reachableDescription = "List the objects reachable from an object by following the named link types, with the distance of each, nearest first."

const reachableInput = `{"type":"object","properties":{` + kgProps + `,` + pinProps +
	`"object_id":{"type":"string","description":"The object to start from."},` +
	`"link_types":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":64,"description":"Names of the link types to follow, or of edge views."},` +
	`"direction":{"type":"string","enum":["out","in","both"],"description":"out follows a link from its source to its target. Default out."},` +
	`"max_depth":{"type":"integer","minimum":1,"maximum":64,"description":"The search ends at this many links from the start. Default 12."},` +
	`"max_nodes":{"type":"integer","minimum":1,"maximum":1000000,"description":"The number of objects the search may visit; a search that would visit more is an error. Default 200000."}` +
	`},"required":["object_id","link_types"],"additionalProperties":false}`

const reachableDataSchema = `{"type":"object","properties":{"object_id":{"type":"string"},"items":{"type":"array","items":{"type":"object",` +
	`"properties":{"object_id":{"type":"string"},"object_type":{"type":"string"},"display_name":{"type":"string"},"depth":{"type":"integer"}},"required":["object_id","object_type","display_name","depth"]}}},` +
	`"required":["object_id","items"]}`

const (
	reachNextWhole = "This is the whole set that can be reached. The start itself is not in it."
	reachNextCut   = "The set was cut at the limit of items, nearest first. Narrow the call with max_depth or with fewer link_types."
)

// ReachableTool is kg_reachable.
func ReachableTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_reachable", Description: reachableDescription, Kind: KindKGRead, Input: json.RawMessage(reachableInput), Output: outputOf(reachableDataSchema),
		Run: func(ctx context.Context, c Call) Result { return runReachable(ctx, deps, c) }}
}

func runReachable(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, withPin("object_id", "link_types", "direction", "max_depth", "max_nodes")...)
	if p != nil {
		return Result{Problem: p}
	}
	kg, _, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	if p := wholeNumbers(obj, "max_depth", "max_nodes"); p != nil {
		return Result{Problem: p}
	}
	id := stringArg(obj, "object_id")
	read := ReadNote{KG: kg, ObjectIDs: []string{id}}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	res, p := svc.AskReachAny(ctx, request(c, kg, id), bodyOf(obj, 0))
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	read.Reads = res.Reads
	// the data of the use case says the object it started from; the tool says its id, and the items nearest first
	objectID, items, ok := reachedOf(res.Data)
	if !ok {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	cut := false
	if rc, ok := res.Meta["result_complete"].(map[string]any); ok {
		cut, _ = rc["truncated"].(bool)
	}
	// the size is kept by the number of items, nearest first: the same call with fewer items would give the same prefix
	for len(items) > 1 && sizeOf(items) > deps.maxBytes() {
		items, cut = items[:len(items)/2], true
	}
	out, count, _, err := answerOf(res.Meta, map[string]any{"object_id": objectID, "items": items}, reachNextWhole, func(m *readMeta) {
		m.Truncated = cut
		m.ResultComplete = !cut
	})
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	if cut {
		out.Next = reachNextCut
	}
	read.Count, read.Truncated = count, cut
	return Result{Structured: out, Read: read}
}

// wholeNumbers refuses the named arguments that are given and are not whole numbers of 1 or more.
func wholeNumbers(obj map[string]json.RawMessage, keys ...string) *kgread.Problem {
	var bad []kgread.FieldError
	for _, key := range keys {
		var n int
		if raw, ok := obj[key]; ok && (json.Unmarshal(raw, &n) != nil || n < 1) {
			bad = append(bad, kgread.FieldError{Pointer: "/" + key, Code: "invalid_input.field_format", Params: map[string]any{"expected": "a whole number, 1 or more"}})
		}
	}
	if len(bad) == 0 {
		return nil
	}
	return &kgread.Problem{Code: "invalid_input.field", Fields: bad}
}

// reachedOf reads the id of the object the walk started from and the items out of the data of the use case.
func reachedOf(data any) (string, []ReachItem, bool) {
	raw, err := json.Marshal(data)
	var d struct {
		Object struct {
			ObjectID string `json:"object_id"`
		} `json:"object"`
		Items []ReachItem `json:"items"`
	}
	if err != nil || json.Unmarshal(raw, &d) != nil {
		return "", nil, false
	}
	if d.Items == nil {
		d.Items = []ReachItem{}
	}
	return d.Object.ObjectID, d.Items, true
}

// ReachItem is one object that was reached, with how many links away it is.
type ReachItem struct {
	ObjectID    string `json:"object_id"`
	ObjectType  string `json:"object_type"`
	DisplayName string `json:"display_name"`
	Depth       int    `json:"depth"`
}
