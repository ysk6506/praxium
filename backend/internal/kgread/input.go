package kgread

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/query"
)

// commonBody is the input every question shares (kg-queries.md 3), in the
// body of a POST. Durations are ISO 8601 texts, as in the query of a GET.
type commonBody struct {
	KGVersionID  string `json:"kg_version_id"`
	Generation   int64  `json:"generation"`
	ChangeSeq    *int64 `json:"change_seq"`
	View         string `json:"view"`
	MinSeq       int64  `json:"min_seq"`
	WaitTimeout  string `json:"wait_timeout"`
	MaxStaleness string `json:"max_staleness"`
	Shape        string `json:"shape"`
	Limit        int    `json:"limit"`
	Cursor       string `json:"cursor"`
}

type attrBody struct {
	Name   string   `json:"name"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
}

type identBody struct {
	Scheme string `json:"scheme"`
	Value  string `json:"value"`
}

type findBody struct {
	commonBody
	ObjectType      string     `json:"object_type"`
	IncludeSubtypes *bool      `json:"include_subtypes"`
	Trait           string     `json:"trait"`
	Attributes      []attrBody `json:"attributes"`
	Identifier      *identBody `json:"identifier"`
	Text            string     `json:"text"`
	ScopeID         string     `json:"scope_id"`
	// Sort and Fields are the order of the items and the attributes they carry (REQ-1304, REQ-1305): a field name, with a minus before it for the greatest first.
	Sort   []string `json:"sort"`
	Fields []string `json:"fields"`
	// CountsByType asks for counts_by_type with the items shape too (ADR-0241).
	CountsByType bool `json:"counts_by_type"`
}

type batchGetBody struct {
	commonBody
	ObjectIDs []string `json:"object_ids"`
	Include   []string `json:"include"`
}

type getBody struct {
	commonBody
	ObjectID   string     `json:"object_id"`
	Identifier *identBody `json:"identifier"`
	Include    []string   `json:"include"`
}

type neighborsBody struct {
	commonBody
	ObjectID  string   `json:"object_id"`
	LinkTypes []string `json:"link_types"`
	Meanings  []string `json:"meanings"`
	Direction string   `json:"direction"`
	MaxSteps  int      `json:"max_steps"`
	PeerTypes []string `json:"peer_types"`
	Sort      []string `json:"sort"`
}

type reachBody struct {
	commonBody
	ObjectID  string   `json:"object_id"`
	LinkTypes []string `json:"link_types"`
	Direction string   `json:"direction"`
	MaxDepth  int      `json:"max_depth"`
	MaxNodes  int      `json:"max_nodes"`
}

// DecodeBody decodes a JSON body into dst. An empty body is the empty object. A field that dst does not know, a value
// of the wrong type and more than one JSON value are refused with the problem; a reader that fails with a
// *BodyTooLargeError is a body over the limit.
func DecodeBody(body io.Reader, dst any) *Problem {
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	err := dec.Decode(dst)
	if err == nil && dec.More() {
		err = errors.New("more than one JSON value")
	}
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	var tooBig *BodyTooLargeError
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &tooBig):
		return &Problem{Code: "invalid_input.body_too_large", Params: map[string]any{"max_bytes": tooBig.Limit}}
	case errors.As(err, &typeErr):
		return fieldProblem(field("/"+strings.ReplaceAll(typeErr.Field, ".", "/"), "invalid_input.field_format",
			map[string]any{"expected": expectedOf(typeErr.Type)}))
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		name := strings.Trim(strings.TrimPrefix(err.Error(), "json: unknown field "), `"`)
		return fieldProblem(field("/"+name, "invalid_input.field", map[string]any{"reason": "unknown_field"}))
	}
	return fieldProblem(field("", "invalid_input.field_format", map[string]any{"expected": "a JSON object"}))
}

// expectedOf names the type a field should have for the answer. A struct is a JSON object; the name of a Go type
// never reaches the caller.
func expectedOf(t reflect.Type) string {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Struct {
		return "object"
	}
	return t.String()
}

// common turns the shared body fields into the input of the queries.
func (b commonBody) common(kg string) (query.Common, *Problem) {
	in := query.Common{KG: kg, KGVersionID: b.KGVersionID, ChangeSeq: b.ChangeSeq, View: b.View,
		Generation: b.Generation, MinSeq: b.MinSeq, Limit: b.Limit, Cursor: b.Cursor, Shape: b.Shape}
	if b.Generation < 0 {
		return in, fieldProblem(field("/generation", "invalid_input.field_format", map[string]any{"expected": "a generation, 1 or more"}))
	}
	if b.MinSeq < 0 || (b.ChangeSeq != nil && *b.ChangeSeq < 0) {
		return in, fieldProblem(field("/min_seq", "invalid_input.field_format", map[string]any{"expected": "a change number, 0 or more"}))
	}
	for name, spec := range map[string]struct {
		text string
		dst  *time.Duration
	}{"wait_timeout": {b.WaitTimeout, &in.WaitTimeout}, "max_staleness": {b.MaxStaleness, &in.MaxStaleness}} {
		if spec.text == "" {
			continue
		}
		d, err := ParseDuration(spec.text)
		if err != nil {
			return in, fieldProblem(field("/"+name, "invalid_input.field_format", map[string]any{"expected": "iso8601_duration"}))
		}
		*spec.dst = d
	}
	return in, nil
}

func identOf(b *identBody) *query.IdentifierFilter {
	if b == nil {
		return nil
	}
	return &query.IdentifierFilter{Scheme: b.Scheme, Value: b.Value}
}

// missing is the problem of a required field that is not there.
func missing(name string) *Problem {
	return &Problem{Code: "invalid_input.field_required", Fields: []FieldError{field("/"+name, "invalid_input.field_required", nil)}}
}

// AskFind reads the JSON body of a find question (kg-queries.md 3) and asks it.
func (s *Service) AskFind(ctx context.Context, req Request, body io.Reader) (Result[query.FindData], *Problem) {
	var none Result[query.FindData]
	var b findBody
	if p := s.Ready(); p != nil {
		return none, p
	}
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	common, p := b.common(req.KG)
	if p != nil {
		return none, p
	}
	in := query.FindInput{Common: common, ObjectType: b.ObjectType, IncludeSubtypes: b.IncludeSubtypes, Trait: b.Trait,
		Identifier: identOf(b.Identifier), Text: b.Text, ScopeID: b.ScopeID, Sort: SortKeys(b.Sort), Fields: b.Fields, CountsByType: b.CountsByType}
	for _, a := range b.Attributes {
		in.Attributes = append(in.Attributes, query.AttrFilter{Name: a.Name, Op: a.Op, Values: a.Values})
	}
	return s.Find(ctx, req, in)
}

// AskGet reads the JSON body of a get question and asks it.
func (s *Service) AskGet(ctx context.Context, req Request, body io.Reader) (Result[query.GetData], *Problem) {
	var none Result[query.GetData]
	var b getBody
	if p := s.Ready(); p != nil {
		return none, p
	}
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	if b.ObjectID == "" && b.Identifier == nil {
		return none, missing("object_id")
	}
	common, p := b.common(req.KG)
	if p != nil {
		return none, p
	}
	return s.Get(ctx, req, query.GetInput{Common: common, ObjectID: b.ObjectID, Identifier: identOf(b.Identifier), Include: b.Include})
}

// AskNeighbors reads the JSON body of a neighbors question and asks it.
func (s *Service) AskNeighbors(ctx context.Context, req Request, body io.Reader) (Result[query.NeighborsData], *Problem) {
	var none Result[query.NeighborsData]
	var b neighborsBody
	if p := s.Ready(); p != nil {
		return none, p
	}
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	if b.ObjectID == "" {
		return none, missing("object_id")
	}
	common, p := b.common(req.KG)
	if p != nil {
		return none, p
	}
	return s.Neighbors(ctx, req, query.NeighborsInput{Common: common, ObjectID: b.ObjectID, LinkTypes: b.LinkTypes,
		Meanings: b.Meanings, Direction: b.Direction, MaxSteps: b.MaxSteps, PeerTypes: b.PeerTypes, Sort: SortKeys(b.Sort)})
}

// SortKeys reads the names of a sort: a field, with a minus before it for the greatest first.
func SortKeys(names []string) []query.SortKey {
	var out []query.SortKey
	for _, n := range names {
		out = append(out, query.SortKey{Field: strings.TrimPrefix(n, "-"), Desc: strings.HasPrefix(n, "-")})
	}
	return out
}

// AskBatchGet reads the JSON body of a batch-get question and asks it.
func (s *Service) AskBatchGet(ctx context.Context, req Request, body io.Reader) (Result[query.BatchGetData], *Problem) {
	var none Result[query.BatchGetData]
	var b batchGetBody
	if p := s.Ready(); p != nil {
		return none, p
	}
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	if len(b.ObjectIDs) == 0 {
		return none, missing("object_ids")
	}
	common, p := b.common(req.KG)
	if p != nil {
		return none, p
	}
	return s.BatchGet(ctx, req, query.BatchGetInput{Common: common, ObjectIDs: b.ObjectIDs, Include: b.Include})
}

// AskReach reads the JSON body of a question of the reachable set and asks it.
func (s *Service) AskReach(ctx context.Context, req Request, body io.Reader) (Result[query.ReachData], *Problem) {
	var none Result[query.ReachData]
	var b reachBody
	if p := s.Ready(); p != nil {
		return none, p
	}
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	if b.ObjectID == "" {
		return none, missing("object_id")
	}
	if len(b.LinkTypes) == 0 {
		return none, missing("link_types")
	}
	common, p := b.common(req.KG)
	if p != nil {
		return none, p
	}
	return s.Reach(ctx, req, query.ReachInput{Common: common, ObjectID: b.ObjectID, LinkTypes: b.LinkTypes, Direction: b.Direction, MaxDepth: b.MaxDepth, MaxNodes: b.MaxNodes})
}

// The forms of the questions whose data an adapter only writes out: the data is a value of the answer, not a type the adapter has to know. The MCP
// tools use them, so that the unit of the adapter imports no type of the queries.

// AskFindAny is AskFind with the data as a value.
func (s *Service) AskFindAny(ctx context.Context, req Request, body io.Reader) (Result[any], *Problem) {
	r, p := s.AskFind(ctx, req, body)
	return Result[any]{Data: r.Data, Meta: r.Meta, Reads: r.Reads, Count: r.Count}, p
}

// AskGetAny is AskGet with the data as a value.
func (s *Service) AskGetAny(ctx context.Context, req Request, body io.Reader) (Result[any], *Problem) {
	r, p := s.AskGet(ctx, req, body)
	return Result[any]{Data: r.Data, Meta: r.Meta, Reads: r.Reads, Count: r.Count}, p
}

// AskNeighborsAny is AskNeighbors with the data as a value.
func (s *Service) AskNeighborsAny(ctx context.Context, req Request, body io.Reader) (Result[any], *Problem) {
	r, p := s.AskNeighbors(ctx, req, body)
	return Result[any]{Data: r.Data, Meta: r.Meta, Reads: r.Reads, Count: r.Count}, p
}

// AskReachAny is AskReach with the data as a value.
func (s *Service) AskReachAny(ctx context.Context, req Request, body io.Reader) (Result[any], *Problem) {
	r, p := s.AskReach(ctx, req, body)
	return Result[any]{Data: r.Data, Meta: r.Meta, Reads: r.Reads, Count: r.Count}, p
}
