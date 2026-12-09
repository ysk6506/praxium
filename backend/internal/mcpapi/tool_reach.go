package mcpapi

import (
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_reachable: the objects that can be reached from one object by following named links, found by the graph function of the query executor
// (REQ-589, REQ-596). The product does not say what a link means for the search: the caller names the link types.

const reachableDescription = "List the objects reachable from an object by following the named link types, with the distance of each, nearest first."

const reachableInput = `{"type":"object","properties":{` + kgProps + `,` +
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

// reachInputOf reads the arguments of the call; it answers the problem when they are wrong.
func reachInputOf(c Call) (ReachInput, *kgread.Problem) {
	obj, p := argsOf(c.Args, "object_id", "link_types", "direction", "max_depth", "max_nodes")
	if p != nil {
		return ReachInput{}, p
	}
	kg, _, p := kgAndDetail(obj)
	if p != nil {
		return ReachInput{}, p
	}
	in := ReachInput{KG: kg, ObjectID: stringArg(obj, "object_id"), Direction: stringArg(obj, "direction")}
	var bad []kgread.FieldError
	if in.ObjectID == "" {
		bad = append(bad, kgread.FieldError{Pointer: "/object_id", Code: "invalid_input.field_required"})
	}
	if raw, ok := obj["link_types"]; !ok || json.Unmarshal(raw, &in.LinkTypes) != nil || len(in.LinkTypes) == 0 {
		bad = append(bad, kgread.FieldError{Pointer: "/link_types", Code: "invalid_input.field_required"})
	}
	for _, f := range []struct {
		key string
		dst *int
	}{{"max_depth", &in.MaxDepth}, {"max_nodes", &in.MaxNodes}} {
		if raw, ok := obj[f.key]; ok && (json.Unmarshal(raw, f.dst) != nil || *f.dst < 1) {
			bad = append(bad, kgread.FieldError{Pointer: "/" + f.key, Code: "invalid_input.field_format", Params: map[string]any{"expected": "a whole number, 1 or more"}})
		}
	}
	if len(bad) > 0 {
		return ReachInput{}, &kgread.Problem{Code: "invalid_input.field", Fields: bad}
	}
	return in, nil
}

func runReachable(ctx context.Context, deps ToolDeps, c Call) Result {
	in, p := reachInputOf(c)
	if p != nil {
		return Result{Problem: p}
	}
	read := ReadNote{KG: in.KG, ObjectIDs: []string{in.ObjectID}}
	if deps.Graph == nil {
		return Result{Problem: &kgread.Problem{Code: "server.unavailable", Params: map[string]any{"reason": "queries_not_served"}}, Read: read}
	}
	ans, p := deps.Graph.Reachable(ctx, c.Subject, in)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	items := ans.Items
	if items == nil {
		items = []ReachItem{}
	}
	// the size is kept by the number of items, nearest first: the same call with fewer items would give the same prefix
	cut := ans.Truncated
	for len(items) > 1 && sizeOf(items) > deps.maxBytes() {
		items, cut = items[:len(items)/2], true
	}
	safe, valuesCut, err := safeData(map[string]any{"object_id": in.ObjectID, "items": items})
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	meta := readMeta{KG: in.KG, Generation: ans.Generation, ChangeSeq: ans.ChangeSeq,
		ResultComplete: !cut, Truncated: cut, Returned: len(items), ValuesTruncated: valuesCut}
	next := reachNextWhole
	if cut {
		next = reachNextCut
	}
	read.Count, read.Truncated = len(items), cut
	return Result{Structured: envelope{Meta: meta, Next: next, Data: safe}, Read: read}
}
