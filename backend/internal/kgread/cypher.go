package kgread

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"regexp"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Cypher on the copy of a KG (ADR-0207): a read-only query on the FalkorDB graph a KG is copied into. The graph has no access control of the
// KG's, so what a caller may ask of it is judged here, in one place the REST route and the MCP tool both go through: the caller must read the whole
// KG, and its grade must be at least the highest sensitivity the graph holds.

// The limits of a Cypher call. The call may ask for less; it may not ask for more.
const (
	CypherDefaultRows      = 200
	CypherMaxRows          = 1000
	CypherDefaultTimeoutMS = 5000
	CypherMaxTimeoutMS     = 30000
	CypherMaxQueryBytes    = 8192
)

// The channels a call comes by.
const (
	CypherREST = "rest"
	CypherMCP  = "mcp"
)

// CypherRequest is one call: who asks, of which KG, the query and its parameters (values, never text that goes into the query), how many rows
// at most and how long the server may work on it.
type CypherRequest struct {
	Subject access.Subject
	// Grade is the grade the caller reads the KG in (Service.CypherGrade of the adapter's own service, which holds the cap of its interface).
	Grade     model.Sensitivity
	KG        string
	Query     string
	Params    map[string]any
	MaxRows   int
	TimeoutMS int
	Trace     string
	// Channel says where the call came from: CypherREST or CypherMCP.
	Channel string
}

// CypherGraph says which graph an answer was read from and how current it is, from the meta node of the graph.
type CypherGraph struct {
	Name           string
	KG             string
	KGVersionID    string
	AppliedSeq     int64
	Generation     int64
	LoadedAt       string
	SchemaVersion  int64
	MaxSensitivity string
}

// CypherAnswer is what a query gave: the columns, the rows (values of JSON: nodes and relationships are objects with `_type`), whether the rows were
// cut at the limit, and the graph.
type CypherAnswer struct {
	Columns   []string
	Rows      [][]any
	Truncated bool
	ElapsedMS int64
	Graph     CypherGraph
}

// CypherReader runs a call. The composition root gives the adapter that holds the connections to FalkorDB, the limits and the audit record; it answers
// with a problem of the catalogue when it refuses.
type CypherReader interface {
	Cypher(ctx context.Context, req CypherRequest) (CypherAnswer, *Problem)
}

var cypherParamName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Normalize checks the call and fills in what it left out; a problem is a wrong field.
func (r *CypherRequest) Normalize() *Problem {
	q := strings.TrimSpace(r.Query)
	bad := queryErrors(q)
	for name := range r.Params {
		if !cypherParamName.MatchString(name) {
			bad = append(bad, field("/params/"+name, "invalid_input.field_format", map[string]any{"expected": "a name of a parameter: a to z, 0 to 9 and _, starting with a letter, at most 32"}))
		}
	}
	if r.MaxRows < 0 || r.MaxRows > CypherMaxRows {
		bad = append(bad, field("/max_rows", "invalid_input.field_format", map[string]any{"expected": "a whole number from 1 to 1000"}))
	}
	if r.TimeoutMS < 0 || r.TimeoutMS > CypherMaxTimeoutMS {
		bad = append(bad, field("/timeout_ms", "invalid_input.field_format", map[string]any{"expected": "milliseconds from 1 to 30000"}))
	}
	if len(bad) > 0 {
		return fieldProblem(bad...)
	}
	r.Query = q
	if r.MaxRows == 0 {
		r.MaxRows = CypherDefaultRows
	}
	if r.TimeoutMS == 0 {
		r.TimeoutMS = CypherDefaultTimeoutMS
	}
	return nil
}

// queryErrors are the wrong fields of the text of a query (already trimmed).
func queryErrors(q string) []FieldError {
	switch {
	case q == "":
		return []FieldError{field("/query", "invalid_input.field_required", map[string]any{})}
	case len(q) > CypherMaxQueryBytes:
		return []FieldError{field("/query", "invalid_input.field_format", map[string]any{"expected": "a query of at most 8192 bytes"})}
	case strings.ContainsRune(q, 0):
		return []FieldError{field("/query", "invalid_input.field_format", map[string]any{"expected": "text without a NUL"})}
	case len(q) >= 7 && strings.EqualFold(q[:7], "CYPHER "):
		return []FieldError{field("/query", "invalid_input.field_format", map[string]any{"expected": "a query that does not start with CYPHER: give the parameters in params"})}
	}
	return nil
}

// CypherParams reads the parameters of a call from JSON: a number with no point and no exponent is an integer, any other number a float, so that
// a value the caller wrote as 2 is not sent as 2.0.
func CypherParams(raw json.RawMessage) (map[string]any, *Problem) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, fieldProblem(field("/params", "invalid_input.field_format", map[string]any{"expected": "a JSON object of values"}))
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		nv, ok := paramValue(v, 0)
		if !ok {
			return nil, fieldProblem(field("/params/"+k, "invalid_input.field_format", map[string]any{"expected": "a null, boolean, number, text, list or object that fits a parameter"}))
		}
		out[k] = nv
	}
	return out, nil
}

// paramValue turns a decoded JSON value into what the writer of literals takes: numbers become int64 or float64, a list []any, an object map[string]any.
func paramValue(v any, depth int) (any, bool) {
	if depth > 6 {
		return nil, false
	}
	switch x := v.(type) {
	case nil, bool, string:
		return x, true
	case json.Number:
		return paramNumber(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			nv, ok := paramValue(e, depth+1)
			if !ok {
				return nil, false
			}
			out[i] = nv
		}
		return out, true
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			nv, ok := paramValue(e, depth+1)
			if !ok {
				return nil, false
			}
			out[k] = nv
		}
		return out, true
	}
	return nil, false
}

// paramNumber is an integer when the number fits one and has no point or exponent, a float otherwise; the infinities and NaN are not numbers.
func paramNumber(x json.Number) (any, bool) {
	if n, err := x.Int64(); err == nil {
		return n, true
	}
	f, err := x.Float64()
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, false
	}
	return f, true
}

// CypherGrade is the grade a Cypher call is judged by: the highest grade the subject may read of every type of the KG. A subject that reads no type
// whole (its grants cover some types only, or, when the row scopes of ADR-0204 exist, only some rows) cannot be served by a copy that has no way to
// cut by type or by row, so it gets a problem. This is the one place where that is decided for the copy.
func (s *Service) CypherGrade(ctx context.Context, subject access.Subject, kgRef string) (model.Sensitivity, *Problem) {
	grade, ok, p := s.QueryGrade(ctx, subject, kgRef)
	if p != nil {
		return "", p
	}
	if !ok {
		return "", &Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "no_whole_read", "kg": kgRef}}
	}
	return grade, nil
}

// CypherAllowed says whether a caller of this grade may read a graph that holds properties up to the sensitivity max: the grade is at least it.
func CypherAllowed(grade, max model.Sensitivity) bool {
	if !max.Valid() {
		max = model.SensitivityOpen
	}
	return grade.Valid() && grade.Rank() >= max.Rank()
}
