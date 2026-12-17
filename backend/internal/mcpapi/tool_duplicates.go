package mcpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// kg_duplicates (ADR-0242 decision 5): the candidates for duplicates of a KG, the list and the one, for reading only. It asks the use cases the REST routes ask
// (kgread.Service.DuplicateList, DuplicateGet), so a candidate is seen by the caller who reads both of its objects and by no one else, and a value of the evidence is read
// again from the objects within the grade of the caller and the cap of the interface. No tool of this interface decides a candidate: an agent reads, a person proposes
// (ADR-0068).

const duplicatesDescription = "Read the candidates for duplicates of the KG: pairs of objects of one type that may be one thing, the likeliest first, with what matched (brief), or one candidate with both objects and the values (full or candidate_id)."

const (
	duplicatesNextList = "The candidates are the likeliest first. Call again with candidate_id to read one with both objects, or with the cursor for more."
	duplicatesNextMore = "The page is full or short of the end of the list. Call again with cursor to read more."
	duplicatesNextOne  = "This is one candidate with both objects as you read them. A value you may not read is masked."
)

const duplicatesInput = `{"type":"object","properties":{` + kgProps + `,` +
	`"candidate_id":{"type":"string","description":"Read this one candidate with both objects. The other filters are then not used."},` +
	`"object_type":{"type":"string","description":"Name of an object type."},` +
	`"verdict":{"type":"string","enum":["same","possibly_same","none"]},` +
	`"min_score":{"type":"number","minimum":0,"maximum":1},` +
	`"state":{"type":"string","enum":["open","decided","stale"],"description":"Default: every state."},` +
	`"source_id":{"type":"string","description":"Candidates one of whose objects came from this source."},` +
	`"evidence":{"type":"string","description":"Candidates that matched on this key or sign."},` +
	`"object_id":{"type":"string","description":"Candidates that have this object."},` +
	`"limit":{"type":"integer","minimum":1,"maximum":50,"description":"Default 20."},` +
	`"cursor":{"type":"string","description":"The cursor of meta.next_cursor of the page before."}` +
	`},"additionalProperties":false}`

const duplicatesMetaSchema = `{"type":"object","properties":{"kg":{"type":"string"},"kg_alias":{"type":["string","null"]},"returned":{"type":"integer"},"total":{"type":"integer"},"total_relation":{"type":"string","enum":["eq","gte"]},` +
	`"result_complete":{"type":"boolean"},"truncated":{"type":"boolean"},"next_cursor":{"type":["string","null"]},"values_truncated":{"type":"boolean"}},"required":["kg","kg_alias","returned","result_complete","truncated","values_truncated"],"additionalProperties":false}`

// The data of kg_duplicates is what REST gives (ADR-0253): the candidates as a list, or the one candidate asked for as one object.
const duplicatesOutput = `{"type":"object","properties":{"meta":` + duplicatesMetaSchema + `,"next":{"type":"string"},"data":{"type":["array","object"],"items":{"type":"object"}}},"required":["meta","next","data"],"additionalProperties":false}`

type duplicatesMeta struct {
	kgName
	Returned       int     `json:"returned"`
	Total          int     `json:"total,omitempty"`
	TotalRelation  string  `json:"total_relation,omitempty"`
	ResultComplete bool    `json:"result_complete"`
	Truncated      bool    `json:"truncated"`
	NextCursor     *string `json:"next_cursor"`
	// ValuesTruncated says a text of the answer was cut to the longest text of a value (as every tool says it).
	ValuesTruncated bool `json:"values_truncated"`
}

// DuplicatesTool is kg_duplicates.
func DuplicatesTool(deps ToolDeps) Tool {
	return Tool{Name: "kg_duplicates", Description: duplicatesDescription, Kind: KindKGRead, Input: json.RawMessage(duplicatesInput), Output: json.RawMessage(duplicatesOutput),
		Run: func(ctx context.Context, c Call) Result { return runDuplicates(ctx, deps, c) }}
}

func runDuplicates(ctx context.Context, deps ToolDeps, c Call) Result {
	obj, p := argsOf(c.Args, "candidate_id", "object_type", "verdict", "min_score", "state", "source_id", "evidence", "object_id", "limit", "cursor")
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
	if id := stringArg(obj, "candidate_id"); id != "" {
		return duplicateOne(ctx, svc, req, id, read, deps.kgName(ctx, kg))
	}
	in, p := duplicateInput(obj)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	res, p := duplicatePage(ctx, deps, svc, req, in)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	items := make([]map[string]any, 0, len(res.Data.Items))
	for _, it := range res.Data.Items {
		items = append(items, svc.DuplicateView(it, full))
	}
	safe, valuesCut, err := safeData(items)
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	m := duplicatesMeta{kgName: deps.kgName(ctx, kg), Returned: len(items), Total: res.Data.Total, TotalRelation: res.Data.TotalRelation, ResultComplete: res.Data.Next == nil, Truncated: res.Data.Truncated,
		ValuesTruncated: valuesCut}
	next := duplicatesNextList
	if n := res.Data.Next; n != nil {
		cur := encodeDuplicateCursor(n.ID, n.Score)
		m.NextCursor, next = &cur, duplicatesNextMore
	}
	read.Reads, read.Count, read.Truncated = res.Reads, len(items), m.Truncated
	return Result{Structured: envelope{Meta: m, Next: next, Data: safe}, Read: read}
}

// duplicatePage reads a page of candidates, and halves the page until it fits what an agent can take in.
func duplicatePage(ctx context.Context, deps ToolDeps, svc *kgread.Service, req kgread.Request, in kgread.DuplicateListInput) (kgread.Result[kgread.DuplicateListData], *kgread.Problem) {
	for {
		res, p := svc.DuplicateList(ctx, req, in)
		if p != nil || sizeOf(res.Data) <= deps.maxBytes() || in.Limit <= 1 {
			return res, p
		}
		in.Limit /= 2
	}
}

func duplicateOne(ctx context.Context, svc *kgread.Service, req kgread.Request, id string, read ReadNote, kgn kgName) Result {
	res, p := svc.DuplicateGet(ctx, req, id)
	if p != nil {
		return Result{Problem: p, Read: read}
	}
	safe, valuesCut, err := safeData(svc.DuplicateView(res.Data, true))
	if err != nil {
		return Result{Problem: &kgread.Problem{Code: "server.internal"}, Read: read}
	}
	read.Reads, read.Count = res.Reads, 1
	return Result{Structured: envelope{Meta: duplicatesMeta{kgName: kgn, Returned: 1, ResultComplete: true, ValuesTruncated: valuesCut}, Next: duplicatesNextOne, Data: safe}, Read: read}
}

// duplicateInput reads the filters of the arguments.
func duplicateInput(obj map[string]json.RawMessage) (kgread.DuplicateListInput, *kgread.Problem) {
	in := kgread.DuplicateListInput{ObjectType: stringArg(obj, "object_type"), Verdict: stringArg(obj, "verdict"), State: stringArg(obj, "state"), SourceID: stringArg(obj, "source_id"),
		Evidence: stringArg(obj, "evidence"), ObjectID: stringArg(obj, "object_id"), Limit: 20}
	if raw, ok := obj["min_score"]; ok {
		if err := json.Unmarshal(raw, &in.MinScore); err != nil || in.MinScore < 0 || in.MinScore > 1 {
			return in, fieldProblem("/min_score", "invalid_input.field_format", map[string]any{"expected": "a number from 0 to 1"})
		}
	}
	if raw, ok := obj["limit"]; ok {
		if err := json.Unmarshal(raw, &in.Limit); err != nil || in.Limit < 1 || in.Limit > kgread.MaxDuplicatePage {
			return in, fieldProblem("/limit", "invalid_input.field_format", map[string]any{"expected": "a whole number from 1 to 50"})
		}
	}
	if cur := stringArg(obj, "cursor"); cur != "" {
		id, score, ok := decodeDuplicateCursor(cur)
		if !ok {
			return in, fieldProblem("/cursor", "invalid_input.field_format", map[string]any{"expected": "the cursor of meta.next_cursor"})
		}
		in.AfterID, in.AfterScore = id, &score
	}
	return in, nil
}

// The cursor is the place the page before ended at: the score and the id of its last candidate. It holds nothing the caller may not see.
func encodeDuplicateCursor(id string, score float64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatFloat(score, 'g', -1, 64) + "|" + id))
}

func decodeDuplicateCursor(text string) (string, float64, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return "", 0, false
	}
	score, id, found := strings.Cut(string(raw), "|")
	n, err := strconv.ParseFloat(score, 64)
	if !found || err != nil || id == "" {
		return "", 0, false
	}
	return id, n, true
}
