package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_find, kg_get and kg_neighbors: the reads of the objects, which are the use cases of core.kgread that the REST routes call. This file turns
// the arguments into the body the use case reads and the answer into meta, next and data; it knows no meaning of an object (REQ-512).

const (
	findDescription      = "Find objects by type, trait, attribute, identifier, or name text."
	getDescription       = "Read one object's attributes with their evidence grade, identifiers, and link counts."
	neighborsDescription = "List the objects linked to an object, grouped by link type."
)

// defaultPageItems is the number of items a page starts with when the caller names none; a page is made smaller when it is too big (REQ-507).
const defaultPageItems = 100

// The fixed sentences of next. No value of the KG is in them.
const (
	nextWhole      = "This is the whole result."
	nextMore       = "The result is not complete. Call this tool again with the same arguments and the cursor argument set to meta.next_cursor, or narrow the call."
	nextSmaller    = " The page was made smaller to keep the answer short."
	nextGetSmaller = "The answer was made smaller: the object has more than fits. Call again with the include argument set to one part at a time."
)

const kgProps = `"kg":{"type":"string","description":"Name or id of the KG. Default main."},` +
	`"detail":{"type":"string","enum":["brief","full"],"description":"brief is the default; full adds the parts a person would open next."}`

// pinProps are the arguments that hold a read to a point of the KG (ADR-0198): a sealed version or a change number, and the generation the caller expects.
const pinProps = `"kg_version_id":{"type":"string","description":"Read the KG as of this sealed version. Not with change_seq."},` +
	`"change_seq":{"type":"integer","minimum":1,"description":"Read the KG as of this change number. Not with kg_version_id."},` +
	`"generation":{"type":"integer","minimum":1,"description":"The generation of the KG the caller expects; another one is refused."},`

// pinArgs are the names of the arguments of pinProps.
var pinArgs = []string{"kg_version_id", "change_seq", "generation"}

// withPin adds the arguments of a pin to the names a tool allows.
func withPin(names ...string) []string { return append(names, pinArgs...) }

const identifierSchema = `{"type":"object","properties":{"scheme":{"type":"string"},"value":{"type":"string"}},"required":["scheme","value"],"additionalProperties":false}`

const findInput = `{"type":"object","properties":{` + kgProps + `,` + pinProps +
	`"object_type":{"type":"string","description":"Name of an object type."},` +
	`"include_subtypes":{"type":"boolean","description":"Also find the objects of the subtypes. Default true."},` +
	`"counts_by_type":{"type":"boolean","description":"Also give the count of the matches of each type in data.counts_by_type. Each count stops at the total cap: count_relation gte says more match. Default false."},` +
	`"trait":{"type":"string","description":"Name of a trait the type must have."},` +
	`"attributes":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"op":{"type":"string"},"values":{"type":"array","items":{"type":"string"}}},"required":["name","op","values"],"additionalProperties":false}},` +
	`"identifier":` + identifierSchema + `,` +
	`"text":{"type":"string","description":"Text to look for in the names of the objects."},` +
	`"scope_id":{"type":"string"},` +
	`"limit":{"type":"integer","minimum":1,"maximum":1000},` +
	`"cursor":{"type":"string","description":"The cursor of meta.next_cursor of the page before."}` +
	`},"additionalProperties":false}`

const getInput = `{"type":"object","properties":{` + kgProps + `,` + pinProps +
	`"object_id":{"type":"string"},"identifier":` + identifierSchema + `,` +
	`"include":{"type":"array","items":{"type":"string","enum":["attributes","identifiers","link_counts","provenance"]}}` +
	`},"additionalProperties":false}`

const neighborsInput = `{"type":"object","properties":{` + kgProps + `,` + pinProps +
	`"object_id":{"type":"string"},` +
	`"link_types":{"type":"array","items":{"type":"string"}},` +
	`"direction":{"type":"string","enum":["out","in","both"]},` +
	`"max_steps":{"type":"integer","minimum":1,"maximum":3},` +
	`"peer_types":{"type":"array","items":{"type":"string"}},` +
	`"limit":{"type":"integer","minimum":1,"maximum":1000},` +
	`"cursor":{"type":"string","description":"The cursor of meta.next_cursor of the page before."}` +
	`},"required":["object_id"],"additionalProperties":false}`

const objectRefSchema = `{"type":"object","properties":{"object_id":{"type":"string"},"object_type":{"type":"string"},"display_name":{"type":"string"}},"required":["object_id","object_type","display_name"]}`

// The data of a list is its rows (ADR-0253): what REST gives in data. What rode beside them (the counts per type, the object a walk starts from, its
// groups) is in meta.
const findDataSchema = `{"type":"array","items":{"type":"object","properties":{"object_id":{"type":"string"},"object_type":{"type":"string"},"display_name":{"type":"string"},"matched_on":{"type":"array","items":{"type":"string"}}},"required":["object_id","object_type","display_name"]}}`

const getDataSchema = `{"type":"object","properties":{"object":` + objectRefSchema + `,` +
	`"attributes":{"type":"array","items":{"type":"object","properties":{"name":{"type":"string"},"value":{},"grade":{"type":"string"},"basis":{"type":"string"},"stale":{"type":"boolean"},"masked":{"type":"boolean"}},"required":["name","value","grade","basis","stale"]}},` +
	`"identifiers":{"type":"array","items":{"type":"object"}},"link_counts":{"type":"object"},"valid":{"type":"object"},"provenance_refs":{"type":"array","items":{"type":"string"}}` +
	`},"required":["object","valid"]}`

const neighborsDataSchema = `{"type":"array","items":{"type":"object"}}`

// readMetaSchema is the schema of meta of the tools that read.
const readMetaSchema = `{"type":"object","properties":{"kg":{"type":"string"},"kg_alias":{"type":["string","null"]},"generation":{"type":"integer"},"change_seq":{"type":"integer"},` +
	`"evidence":{"type":"object","properties":{"fact":{"type":"integer"},"assumed":{"type":"integer"},"unknown":{"type":"integer"}},"required":["fact","assumed","unknown"],"additionalProperties":false},` +
	`"result_complete":{"type":"boolean"},"truncated":{"type":"boolean"},"returned":{"type":"integer"},"next_cursor":{"type":["string","null"]},` +
	`"values_truncated":{"type":"boolean"},"pinned":{"type":"boolean"},"kg_version_id":{"type":"string"},` +
	`"counts_by_type":{"type":"array","items":{"type":"object"}},"object":` + objectRefSchema + `,"object_id":{"type":"string"},"groups":{"type":"array","items":{"type":"object"}},` +
	`"resolved_from":{"type":"string"},"not_found":{"type":"array","items":{"type":"string"}},"from":{"type":"object"},"to":{"type":"object"},"counts":{"type":"object"},` +
	`"health_hint":{"type":"object","properties":{"has_unhealthy_inputs":{"type":"boolean"},"worst_state":{"type":"string"},"total":{"type":"integer"},"items":{"type":"array","items":{"type":"object"}}},"required":["has_unhealthy_inputs","worst_state","total","items"],"additionalProperties":false}},` +
	`"required":["kg","kg_alias","generation","change_seq","result_complete","truncated","returned","next_cursor","values_truncated"],"additionalProperties":false}`

// outputOf is the schema of the answer of a tool that reads, around the schema of its data.
func outputOf(data string) json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"meta":` + readMetaSchema + `,"next":{"type":"string"},"data":` + data + `},"required":["meta","next","data"],"additionalProperties":false}`)
}

// FindTool is kg_find.
func FindTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_find", Description: findDescription, Kind: KindKGRead, Input: json.RawMessage(findInput), Output: outputOf(findDataSchema),
		Run: func(ctx context.Context, c Call) Result { return runFind(ctx, deps, c) }}
}

// GetTool is kg_get.
func GetTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_get", Description: getDescription, Kind: KindKGRead, Input: json.RawMessage(getInput), Output: outputOf(getDataSchema),
		Run: func(ctx context.Context, c Call) Result { return runGet(ctx, deps, c) }}
}

// NeighborsTool is kg_neighbors.
func NeighborsTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_neighbors", Description: neighborsDescription, Kind: KindKGRead, Input: json.RawMessage(neighborsInput), Output: outputOf(neighborsDataSchema),
		Run: func(ctx context.Context, c Call) Result { return runNeighbors(ctx, deps, c) }}
}

func (d ToolDeps) maxBytes() int {
	if d.MaxResultBytes > 0 {
		return d.MaxResultBytes
	}
	return DefaultMaxResultBytes
}

// request is who asks and what they name, for the use case.
func request(c Call, kg, object string) kgread.Request {
	return kgread.Request{Subject: c.Subject, Trace: c.Trace, KG: kg, Object: object, Agent: true}
}

// bodyOf writes the arguments that are left, with the shape of items, as the body the use case reads, taking the limit it was given to start from.
func bodyOf(obj map[string]json.RawMessage, limit int) *bytes.Reader {
	out := make(map[string]json.RawMessage, len(obj)+2)
	for k, v := range obj {
		out[k] = v
	}
	out["shape"] = json.RawMessage(`"items"`)
	if limit > 0 {
		out["limit"] = json.RawMessage(itoa(limit))
	}
	b, _ := json.Marshal(out)
	return bytes.NewReader(b)
}

// startLimit is the number of items a page starts with: the limit the caller gave, or the default. A limit that is not a number is left to the use
// case to refuse.
func startLimit(obj map[string]json.RawMessage) int {
	var n int
	if raw, ok := obj["limit"]; ok {
		if json.Unmarshal(raw, &n) != nil || n < 1 {
			return 0
		}
		return n
	}
	return defaultPageItems
}

func stringArg(obj map[string]json.RawMessage, key string) string {
	var s string
	_ = json.Unmarshal(obj[key], &s)
	return s
}

func runFind(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, withPin("object_type", "include_subtypes", "counts_by_type", "trait", "attributes", "identifier", "text", "scope_id", "limit", "cursor")...)
	if p != nil {
		return Result{Problem: p}
	}
	kg, _, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p}
	}
	req := request(c, kg, "")
	read := ReadNote{KG: kg}
	if t := stringArg(obj, "object_type"); t != "" {
		read.ObjectTypes = []string{t}
	}
	limit := startLimit(obj)
	res, _, smaller, p := fitPage(limit, deps.maxBytes(), func(n int) (kgread.Result[any], *kgread.Problem) {
		return svc.AskFindAny(ctx, req, bodyOf(obj, n))
	})
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	read.Reads = res.Reads
	return pageResult(res.Meta, res.Data, smaller, read)
}

func runNeighbors(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, withPin("object_id", "link_types", "direction", "max_steps", "peer_types", "limit", "cursor")...)
	if p != nil {
		return Result{Problem: p}
	}
	kg, _, p := kgAndDetail(obj)
	if p != nil {
		return Result{Problem: p}
	}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p}
	}
	id := stringArg(obj, "object_id")
	req := request(c, kg, id)
	read := ReadNote{KG: kg, ObjectIDs: []string{id}}
	res, _, smaller, p := fitPage(startLimit(obj), deps.maxBytes(), func(n int) (kgread.Result[any], *kgread.Problem) {
		return svc.AskNeighborsAny(ctx, req, bodyOf(obj, n))
	})
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	read.Reads = res.Reads
	return pageResult(res.Meta, res.Data, smaller, read)
}

// pageResult makes the result of a page of items: the next sentence says whether there is more and whether the page was made smaller.
func pageResult(meta map[string]any, data any, smaller bool, read ReadNote) Result {
	first, count, more, err := answerOf(meta, data, "", nil)
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	next := nextWhole
	if more {
		next = nextMore
	}
	if smaller {
		next += nextSmaller
	}
	first.Next = next
	read.Count, read.Truncated = count, more
	return Result{Structured: first, Read: read}
}

// getInclude says which parts an object is read with: what the caller named, else the attributes, and for full also the identifiers, the link
// counts and the provenance.
func getInclude(obj map[string]json.RawMessage, full bool) ([]string, *kgread.Problem) {
	if raw, ok := obj["include"]; ok {
		var names []string
		if err := json.Unmarshal(raw, &names); err != nil {
			return nil, fieldProblem("/include", "invalid_input.field_format", map[string]any{"expected": "a list of names"})
		}
		for _, n := range names {
			if n == "evidence" {
				return nil, &kgread.Problem{Code: "invalid_input.include_unknown", Params: map[string]any{"detail": "evidence is not a part of this tool; the grade of each attribute is in attributes"}}
			}
		}
		return names, nil
	}
	if full {
		return []string{"attributes", "identifiers", "link_counts", "provenance"}, nil
	}
	return []string{"attributes"}, nil
}

// getArgs reads the arguments of kg_get: the arguments, the KG and the parts to include.
func getArgs(c Call) (obj map[string]json.RawMessage, kg string, include []string, p *kgread.Problem) {
	obj, p = argsOf(c.Args, withPin("object_id", "identifier", "include")...)
	if p != nil {
		return nil, "", nil, p
	}
	kg, full, p := kgAndDetail(obj)
	if p != nil {
		return nil, "", nil, p
	}
	include, p = getInclude(obj, full)
	return obj, kg, include, p
}

// askGet asks the use case for the object with the given parts.
func askGet(ctx context.Context, svc *kgread.Service, req kgread.Request, obj map[string]json.RawMessage, parts []string) (kgread.Result[any], *kgread.Problem) {
	withInclude := make(map[string]json.RawMessage, len(obj)+1)
	for k, v := range obj {
		withInclude[k] = v
	}
	withInclude["include"], _ = json.Marshal(parts)
	return svc.AskGetAny(ctx, req, bodyOf(withInclude, 0))
}

func runGet(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, kg, include, p := getArgs(c)
	if p != nil {
		return Result{Problem: p}
	}
	svc, p := deps.service()
	if p != nil {
		return Result{Problem: p}
	}
	id := stringArg(obj, "object_id")
	req := request(c, kg, id)
	read := ReadNote{KG: kg}
	if id != "" {
		read.ObjectIDs = []string{id}
	}
	res, p := askGet(ctx, svc, req, obj, include)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	next, narrowed := nextWhole, false
	if _, has := obj["include"]; !has && sizeOf(res.Data) > deps.maxBytes() && len(include) > 1 {
		// the object has more than fits: the parts beyond the attributes are asked for one call at a time
		if res, p = askGet(ctx, svc, req, obj, []string{"attributes"}); p != nil {
			return Result{Problem: p, Read: read}
		}
		next, narrowed = nextGetSmaller, true
	}
	out, count, _, err := answerOf(res.Meta, res.Data, next, func(m *readMeta) {
		m.Truncated = m.Truncated || narrowed
		m.ResultComplete = m.ResultComplete && !narrowed
	})
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	read.Count, read.Truncated = count, narrowed
	read.Reads = res.Reads
	return Result{Structured: out, Read: read}
}

// service is the use case of the KG as it is now, or the problem of a server that has no store to read.
func (d ToolDeps) service() (*kgread.Service, *kgread.Problem) {
	var svc *kgread.Service
	if d.Reads != nil {
		svc = d.Reads()
	}
	if svc == nil {
		return nil, &kgread.Problem{Code: "server.unavailable", Params: map[string]any{"reason": "no_store"}}
	}
	return svc, svc.Ready()
}
