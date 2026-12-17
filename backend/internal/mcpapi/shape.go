package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// How every tool that reads says its answer (kg-mcp.md 4.1): meta, next, data, in that order, so that a client that cuts the end of the text keeps
// the mark of the cut and what to do next. meta is the envelope of REST made short, next a fixed sentence, data what REST gives with the text of
// the KG made safe to read (kg-mcp.md 4.3).

// maxValueRunes is the longest text of a value of the KG in an answer. A value that is cut is marked in meta.
const maxValueRunes = 500

// DefaultMaxResultBytes is the size an answer may have before the page is made smaller (about 8000 tokens, REQ-507).
const DefaultMaxResultBytes = 32 << 10

// readMeta is the envelope of the answer, made short: which KG and which point of it, what the evidence under it is, whether the answer is whole,
// how many items it holds, where the next page is, and whether anything was cut.
type readMeta struct {
	kgName

	Generation      int64          `json:"generation"`
	ChangeSeq       int64          `json:"change_seq"`
	Evidence        map[string]int `json:"evidence,omitempty"`
	ResultComplete  bool           `json:"result_complete"`
	Truncated       bool           `json:"truncated"`
	Returned        int            `json:"returned"`
	NextCursor      *string        `json:"next_cursor"`
	ValuesTruncated bool           `json:"values_truncated"`
	// Pinned says the read was held to a version or a change number the call named; KGVersionID is the version when it named one (ADR-0198).
	Pinned      bool    `json:"pinned,omitempty"`
	KGVersionID *string `json:"kg_version_id,omitempty"`
	// Extra is what rides beside the rows of a list (the counts per type of a search, the object a walk starts from, the groups of links, the ids a batch did
	// not find): the same meta keys REST gives (ADR-0253). It is written among the keys above.
	Extra map[string]any `json:"-"`
	// HealthHint says whether what the answer read has an input that is not healthy, and which, at most three of them (ADR-0203, REQ-187). It is not there when
	// the server judges no health.
	HealthHint map[string]any `json:"health_hint,omitempty"`
}

// MarshalJSON writes the keys of the short meta and the extra keys of a list beside them.
func (m readMeta) MarshalJSON() ([]byte, error) {
	type plain readMeta
	raw, err := json.Marshal(plain(m))
	if err != nil || len(m.Extra) == 0 {
		return raw, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	for k, v := range m.Extra {
		if _, taken := out[k]; !taken {
			out[k] = v
		}
	}
	return json.Marshal(out)
}

type envelope struct {
	Meta any    `json:"meta"`
	Next string `json:"next"`
	Data any    `json:"data"`
}

// metaOf shortens the meta of the use case. A part that is not there is left empty.
func metaOf(full map[string]any, returned int) readMeta {
	m := readMeta{Evidence: map[string]int{"fact": 0, "assumed": 0, "unknown": 0}, Returned: returned}
	asOf, _ := full["as_of"].(map[string]any)
	m.KG, _ = asOf["kg"].(string)
	if alias, ok := asOf["kg_alias"].(string); ok {
		m.KGAlias = &alias
	}
	m.Generation = int64Of(asOf["generation"])
	m.ChangeSeq = int64Of(asOf["change_seq"])
	m.Pinned, _ = asOf["pinned"].(bool)
	if v, ok := asOf["sealed_version"].(string); ok && v != "" {
		m.KGVersionID = &v
	}
	if ev, ok := full["evidence"].(map[string]any); ok {
		if counts, ok := ev["counts"].(map[string]any); ok {
			for k := range m.Evidence {
				m.Evidence[k] = int(int64Of(counts[k]))
			}
		}
	}
	if rc, ok := full["result_complete"].(map[string]any); ok {
		m.Truncated, _ = rc["truncated"].(bool)
		if c, ok := rc["next_cursor"].(string); ok && c != "" {
			m.NextCursor = &c
		}
	}
	m.ResultComplete = !m.Truncated && m.NextCursor == nil
	m.HealthHint, _ = full["health_hint"].(map[string]any)
	return m
}

func int64Of(v any) int64 {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int64:
		return x
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

// safeData turns the data of the use case into a value of JSON whose texts are made safe to read: control characters, characters that do not show
// and the controls of direction are taken out, and a text over maxValueRunes is cut. cut says whether a text was cut.
func safeData(data any) (out any, cut bool, err error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, false, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false, err
	}
	return safeValue(v, &cut), cut, nil
}

func safeValue(v any, cut *bool) any {
	switch x := v.(type) {
	case string:
		s, truncated := kgread.CleanText(x, maxValueRunes)
		*cut = *cut || truncated
		return s
	case []any:
		for i := range x {
			x[i] = safeValue(x[i], cut)
		}
		return x
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			ck, truncated := kgread.CleanText(k, maxValueRunes)
			*cut = *cut || truncated
			out[ck] = safeValue(e, cut)
		}
		return out
	}
	return v
}

// itemCount is how many items an answer holds: the length of its list, or 1 for an answer that is one thing.
func itemCount(data any) int {
	if rows, ok := data.([]any); ok {
		return len(rows)
	}
	return 1
}

// answerOf builds the structured value of an answer from what the use case read.
// A list is given as REST gives it: its rows are the data, and what rode beside them is in meta (kgread.ListShape).
func answerOf(full map[string]any, data any, next string, extra func(*readMeta)) (envelope, int, bool, error) {
	rows, beside, isList := kgread.ListShape(data)
	if isList {
		data = rows
	}
	safe, cut, err := safeData(data)
	if err != nil {
		return envelope{}, 0, false, err
	}
	count := itemCount(safe)
	meta := metaOf(full, count)
	if len(beside) > 0 {
		safeBeside, cutBeside, err := safeData(beside)
		if err != nil {
			return envelope{}, 0, false, err
		}
		meta.Extra, _ = safeBeside.(map[string]any)
		cut = cut || cutBeside
	}
	meta.ValuesTruncated = cut
	if extra != nil {
		extra(&meta)
	}
	return envelope{Meta: meta, Next: next, Data: safe}, count, meta.Truncated || meta.NextCursor != nil, nil
}

// sizeOf is the size of a value written as JSON.
func sizeOf(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 1 << 30
	}
	return len(b)
}

// fitPage asks for a page, and when its data is bigger than max asks again for half as many items, down to one. The size is never cut by bytes: a
// page that is asked for again is a page whose cursor does not skip an item (REQ-507). smaller says whether the page was made smaller than asked.
func fitPage[D any](limit, max int, ask func(limit int) (kgread.Result[D], *kgread.Problem)) (res kgread.Result[D], used int, smaller bool, p *kgread.Problem) {
	used = limit
	for {
		res, p = ask(used)
		if p != nil || sizeOf(res.Data) <= max || used <= 1 {
			return res, used, smaller, p
		}
		used, smaller = used/2, true
	}
}

// fieldProblem is the problem of one field that is wrong in the arguments.
func fieldProblem(pointer, code string, params map[string]any) *kgread.Problem {
	return &kgread.Problem{Code: "invalid_input.field", Fields: []kgread.FieldError{{Pointer: pointer, Code: code, Params: params}}}
}

// argsOf reads the arguments of a call as an object and refuses a name that is not one of allowed (the name is cleaned where it is repeated).
func argsOf(args json.RawMessage, allowed ...string) (map[string]json.RawMessage, *kgread.Problem) {
	obj := map[string]json.RawMessage{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &obj); err != nil {
			return nil, fieldProblem("", "invalid_input.field_format", map[string]any{"expected": "object"})
		}
	}
	ok := map[string]bool{"kg": true, "detail": true}
	for _, a := range allowed {
		ok[a] = true
	}
	var fields []kgread.FieldError
	for key := range obj {
		if !ok[key] {
			fields = append(fields, kgread.FieldError{Pointer: "/" + cleanShort(key), Code: "invalid_input.field", Params: map[string]any{"reason": "unknown_field"}})
		}
	}
	if len(fields) > 0 {
		sort.Slice(fields, func(i, j int) bool { return fields[i].Pointer < fields[j].Pointer })
		return nil, &kgread.Problem{Code: "invalid_input.field", Fields: fields}
	}
	return obj, nil
}

// kgAndDetail takes the two arguments every tool has out of the arguments: the KG (main when none) and whether the detail is full.
func kgAndDetail(obj map[string]json.RawMessage) (kg string, full bool, p *kgread.Problem) {
	kg = "main"
	if raw, ok := obj["kg"]; ok {
		if err := json.Unmarshal(raw, &kg); err != nil || kg == "" {
			return "", false, fieldProblem("/kg", "invalid_input.field_format", map[string]any{"expected": "a name or an id of a KG"})
		}
	}
	if raw, ok := obj["detail"]; ok {
		var d string
		if err := json.Unmarshal(raw, &d); err != nil || (d != "brief" && d != "full") {
			return "", false, fieldProblem("/detail", "invalid_input.field_format", map[string]any{"expected": "brief or full"})
		}
		full = d == "full"
	}
	delete(obj, "kg")
	delete(obj, "detail")
	return kg, full, nil
}

// kgName is how every answer of the tools names the KG it was read from (ADR-0253 decision 4): `kg` is the id and `kg_alias` the alias ("main" for the production
// KG, null for any other), whatever the call wrote to name the KG. It is the same two members REST gives, and no answer repeats what the call said.
type kgName struct {
	KG      string  `json:"kg"`
	KGAlias *string `json:"kg_alias"`
}

// kgName resolves the KG of a call. A KG that cannot be found (the call is then refused before an answer is made) keeps the name it came with and no alias.
func (d ToolDeps) kgName(ctx context.Context, ref string) kgName {
	if d.Reads != nil {
		if svc := d.Reads(); svc != nil {
			r := svc.KGRef(ctx, ref)
			return kgName{KG: r.ID, KGAlias: r.Alias}
		}
	}
	return kgName{KG: ref}
}
