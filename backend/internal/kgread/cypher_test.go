package kgread_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The Cypher query on the copy of a KG (ADR-0207): the call is checked and filled in once for the REST route and the MCP tool, the parameters keep their
// number types, and the grade a call is judged by is the highest grade the caller reads of every type, or the caller is refused.

// [REQ-1182]
func TestACypherCallIsCheckedAndFilledIn(t *testing.T) {
	r := kgread.CypherRequest{Query: "  MATCH (n) RETURN n  "}
	if p := r.Normalize(); p != nil || r.Query != "MATCH (n) RETURN n" || r.MaxRows != kgread.CypherDefaultRows || r.TimeoutMS != kgread.CypherDefaultTimeoutMS {
		t.Fatalf("a call is trimmed and given its limits: %+v %+v", r, p)
	}
	r = kgread.CypherRequest{Query: "RETURN 1", MaxRows: 5, TimeoutMS: 100}
	if p := r.Normalize(); p != nil || r.MaxRows != 5 || r.TimeoutMS != 100 {
		t.Fatalf("a call keeps the limits it asks for: %+v %+v", r, p)
	}
	bad := []struct {
		pointer string
		req     kgread.CypherRequest
	}{
		{"/query", kgread.CypherRequest{Query: ""}},
		{"/query", kgread.CypherRequest{Query: strings.Repeat("x", kgread.CypherMaxQueryBytes+1)}},
		{"/query", kgread.CypherRequest{Query: "cypher a=1 RETURN $a"}},
		{"/query", kgread.CypherRequest{Query: "RETURN 1\x00"}},
		{"/params/Bad", kgread.CypherRequest{Query: "RETURN 1", Params: map[string]any{"Bad": 1}}},
		{"/params/a b", kgread.CypherRequest{Query: "RETURN 1", Params: map[string]any{"a b": 1}}},
		{"/params/" + strings.Repeat("a", 33), kgread.CypherRequest{Query: "RETURN 1", Params: map[string]any{strings.Repeat("a", 33): 1}}},
		{"/max_rows", kgread.CypherRequest{Query: "RETURN 1", MaxRows: kgread.CypherMaxRows + 1}},
		{"/max_rows", kgread.CypherRequest{Query: "RETURN 1", MaxRows: -1}},
		{"/timeout_ms", kgread.CypherRequest{Query: "RETURN 1", TimeoutMS: kgread.CypherMaxTimeoutMS + 1}},
	}
	for _, c := range bad {
		req := c.req
		p := req.Normalize()
		if p == nil || p.Code != "invalid_input.field" || len(p.Fields) == 0 || p.Fields[0].Pointer != c.pointer {
			t.Errorf("%q is not refused at its pointer: %+v", c.pointer, p)
		}
	}
}

// A number with no point and no exponent is an integer and any other number a float, so a value written as 2 is not sent as 2.0; nesting is kept; what has
// no literal (infinity, too deep) is refused; no parameters is none.
//
// [REQ-1182]
func TestParametersKeepTheirNumberTypes(t *testing.T) {
	got, p := kgread.CypherParams(json.RawMessage(`{"a":2,"b":2.0,"c":1e3,"d":9223372036854775807,"e":9223372036854775808,"f":[1,2.5,{"g":-1}],"h":"x","i":null,"j":true}`))
	if p != nil {
		t.Fatal(p)
	}
	want := map[string]any{"a": int64(2), "b": 2.0, "c": 1000.0, "d": int64(9223372036854775807), "e": 9223372036854775808.0,
		"f": []any{int64(1), 2.5, map[string]any{"g": int64(-1)}}, "h": "x", "i": nil, "j": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the parameters are %#v", got)
	}
	for _, raw := range []string{``, `null`, `  `} {
		if m, p := kgread.CypherParams(json.RawMessage(raw)); m != nil || p != nil {
			t.Errorf("%q is no parameters: %v %v", raw, m, p)
		}
	}
	for _, raw := range []string{`[1]`, `"x"`, `{"a":1e999}`, `{"a":[[[[[[[[1]]]]]]]]}`, `{`} {
		if _, p := kgread.CypherParams(json.RawMessage(raw)); p == nil || p.Code != "invalid_input.field" {
			t.Errorf("%q is accepted: %v", raw, p)
		}
	}
}

// A caller may read a graph when its grade is at least the highest sensitivity the graph holds; what is not a grade is the lowest.
//
// [REQ-1180] [REQ-1182]
func TestACallerReadsAGraphThatHoldsNoMoreThanItsGrade(t *testing.T) {
	g := []model.Sensitivity{model.SensitivityOpen, model.SensitivityRestricted, model.SensitivityConfidential}
	for i, grade := range g {
		for j, max := range g {
			if got := kgread.CypherAllowed(grade, max); got != (i >= j) {
				t.Errorf("grade %s, graph %s: %v", grade, max, got)
			}
		}
	}
	if !kgread.CypherAllowed(model.SensitivityOpen, "") || kgread.CypherAllowed("", model.SensitivityOpen) || kgread.CypherAllowed("nonsense", model.SensitivityOpen) {
		t.Error("a graph that says nothing holds open; a caller that has no grade reads nothing")
	}
}

// The grade of a Cypher call is the grade of the grants over every type; a caller whose grants cover some types only, or whose grants cannot be read, is
// refused, since the copy has no way to cut by type (and the row scopes of ADR-0204 will come here too).
//
// [REQ-1182]
func TestTheGradeOfACypherCallIsTheOneOfTheGrantsOrARefusal(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.withGrants(book{})
	if g, p := w.svc.CypherGrade(ctx, w.req("main").Subject, "main"); p != nil || g != model.SensitivityOpen {
		t.Fatalf("the default grade is open: %q %v", g, p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{}, access.GradeConfidential)}})
	if g, p := w.svc.CypherGrade(ctx, w.req("main").Subject, "main"); p != nil || g != model.SensitivityConfidential {
		t.Fatalf("a whole grant gives its grade: %q %v", g, p)
	}
	w.withGrants(book{grants: []access.Grant{viewerGrant(access.Scope{Members: []access.Member{{Kind: access.MemberType, ID: "Rack"}}}, access.GradeConfidential)}})
	if _, p := w.svc.CypherGrade(ctx, w.req("main").Subject, "main"); p == nil || p.Code != "permission.not_in_scope" || p.Params["reason"] != "no_whole_read" {
		t.Fatalf("a grant of a type is no whole read: %+v", p)
	}
	w.withGrants(book{err: errors.New("the book is down")})
	if _, p := w.svc.CypherGrade(ctx, w.req("main").Subject, "main"); p == nil || p.Code != "server.unavailable" {
		t.Fatalf("a book that cannot be read reads nothing: %+v", p)
	}
}

// [REQ-1182] A caller whose only read grant cuts the objects by a condition (ADR-0204) is refused for the Cypher call too: the graph holds
// every object and has no row scope, so a condition cannot be kept; the refusal is the one of the types, whichever the grade.
func TestACypherCallOfACallerWithOnlyObjectConditionsIsRefused(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.svc.Registry = scopedRegistry(t, w)
	cond := access.Scope{Conditions: map[string][]string{"domain_scope_label": {"alpha"}}}
	for _, grade := range []access.Grade{access.GradeOpen, access.GradeRestricted, access.GradeConfidential} {
		w.withGrants(book{grants: []access.Grant{viewerGrant(cond, grade)}})
		g, p := w.svc.CypherGrade(ctx, w.req("main").Subject, "main")
		if p == nil || p.Code != "permission.not_in_scope" || p.Params["reason"] != "no_whole_read" {
			t.Fatalf("grade %s: an object condition is no whole read: %q %+v", grade, g, p)
		}
	}
	// one grant that reads the whole KG beside it lifts the refusal, at the grade of that grant
	whole := viewerGrant(access.Scope{}, access.GradeOpen)
	whole.ID = "g-2"
	w.withGrants(book{grants: []access.Grant{viewerGrant(cond, access.GradeConfidential), whole}})
	if g, p := w.svc.CypherGrade(ctx, w.req("main").Subject, "main"); p != nil || g != model.SensitivityOpen {
		t.Fatalf("a whole grant beside the condition: %q %+v", g, p)
	}
}
