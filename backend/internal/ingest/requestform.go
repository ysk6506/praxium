package ingest

import (
	"fmt"
	"sort"
	"strings"
)

// The formats a body of a request is written in (ADR-0239).
const (
	FormatJSON = "json"
	FormatForm = "form"
)

// IsForm says that the body of the request is sent as a form.
func (r Request) IsForm() bool { return r.Format == FormatForm }

// checkFormat checks the format of the body, and for a form that the body and the pagination can be written as one.
func (r Request) checkFormat(c *collector, source string, d Dataset, at string) {
	bad := func(reason string, steps ...any) {
		c.add(ecAdReqFormat, at+ptr(steps...), Params{"source": source, "dataset": d.ID, "field": clip(fieldOf(steps), idClipAt), "reason": reason},
			"source %s, dataset %s: %s %s", source, d.ID, fieldOf(steps), reason)
	}
	switch r.Format {
	case "", FormatJSON:
		return
	case FormatForm:
	default:
		bad("is json or form", "request", "format")
		return
	}
	if r.Method != MethodPost {
		bad("form is for a POST", "request", "format")
	}
	names := make([]string, 0, len(r.Body))
	for k := range r.Body {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if reason := formValueProblem(r.Body[k]); reason != "" {
			bad(reason, "request", "body", k)
		}
	}
	for _, field := range formPageParams(d.Pagination) {
		bad("is a path with a dot, and a form has no objects: write one name", "pagination", field)
	}
}

// formPageParams are the fields of the pagination whose name is a path with a dot where the parameters go in the body of a form.
func formPageParams(p *Pagination) []string {
	if p == nil || !p.inBody() || !p.BodyPaths() {
		return nil
	}
	var out []string
	for _, f := range []struct{ field, name string }{{"page_param", p.PageParam}, {"offset_param", p.OffsetParam}, {"size_param", p.SizeParam}, {"cursor_param", p.CursorParam}} {
		if containsDot(f.name) {
			out = append(out, f.field)
		}
	}
	return out
}

// fieldOf is the name of a field as a person reads it (request.body.name).
func fieldOf(steps []any) string {
	out := ""
	for i, st := range steps {
		if i > 0 {
			out += "."
		}
		out += fmt.Sprint(st)
	}
	return out
}

func containsDot(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			return true
		}
	}
	return false
}

// formValueProblem says why a value of a form body is not a text, a number, a boolean or a list of those, or "".
func formValueProblem(v any) string {
	switch x := v.(type) {
	case string, bool, float64, int, int64, nil:
		if v == nil {
			return "is null; a form has no null (leave the name out)"
		}
		return ""
	case []any:
		if len(x) > MaxFormListValues {
			return "has more values in a list than a form may have (100)"
		}
		for _, e := range x {
			switch e.(type) {
			case string, bool, float64, int, int64:
			default:
				return "is a list that holds a value that is not a text, a number or a boolean"
			}
		}
		return ""
	}
	if _, ok := v.(map[string]any); ok {
		return "is an object; a form has no objects"
	}
	return "is a value a form cannot hold"
}

// MaxFormListValues is the most values one name of a form body may have.
const MaxFormListValues = 100

// RequestFormats lists the formats a body may be written in.
func RequestFormats() []string { return []string{FormatJSON, FormatForm} }

// checkTransform checks the transform of a column (ADR-0239).
func (col Column) checkTransform(c *collector, at, where, source, dataset, adapter string) {
	if len(col.Transform) == 0 {
		return
	}
	reason := ""
	step := 0
	switch {
	case adapter != AdapterHTTP && adapter != AdapterPostgres:
		reason = "a dataset of the " + adapter + " adapter has no record to transform; only an http or postgres dataset does"
	case col.Value != nil:
		reason = "a column that has a constant value reads no text to transform"
	default:
		step, reason = transformProblem(col.Transform)
	}
	if reason == "" {
		return
	}
	c.add(ecAdTransform, at+ptr(step), Params{"source": source, "dataset": dataset, "column": clip(col.Name, idClipAt), "step": step, "reason": reason},
		"%s: the transform of column %q: %s", where, clip(col.Name, idClipAt), reason)
}

// The values of connection.follow_scope (ADR-0239).
const (
	FollowBasePath = "base_path"
	FollowOrigin   = "origin"
)

// FollowScopes lists the values of follow_scope.
func FollowScopes() []string { return []string{FollowBasePath, FollowOrigin} }

// checkFollowScope checks the scope of the links that may be followed and gives its default.
func (cn *Connection) checkFollowScope(c *collector, id string) {
	switch cn.FollowScope {
	case "":
		cn.FollowScope = FollowBasePath
	case FollowBasePath, FollowOrigin:
	default:
		c.add(ecAdFollowScope, ptr("connection", "follow_scope"), Params{"source": id, "value": clip(cn.FollowScope, idClipAt), "allowed": FollowScopes()},
			"source %s: follow_scope %q is not one of %s. The default, base_path, follows links only under the path of base_url; origin follows links anywhere on the same server; a link to another server is never followed", id, clip(cn.FollowScope, idClipAt), strings.Join(FollowScopes(), ", "))
	}
}

// checkFollow checks the follow of a request: it is the address, which a value of the step before gives whole, and nothing else.
func (r Request) checkFollow(c *collector, source string, d Dataset, at string) {
	bad := func(reason string) {
		c.add(ecAdFollowInvalid, at+ptr("follow"), Params{"source": source, "dataset": d.ID, "field": "request.follow", "reason": reason},
			"source %s, dataset %s: request.follow %s", source, d.ID, reason)
	}
	names, ok := ParentVars(r.Follow)
	switch {
	case r.Path != "":
		bad("is given with a path; a request has one of them")
	case c.pv == nil:
		bad("is for a step that takes values from the step before it (from.values)")
	case !ok || len(names) != 1 || (r.Follow != "{from."+names[0]+"}" && r.Follow != "{parent."+names[0]+"}"):
		bad("is not exactly one value of the step before, written {from.<name>}")
	case !c.pv.names[names[0]]:
		bad("names a value that from.values does not declare")
	case c.pv.batch == names[0]:
		bad("is a batch of values; an address is one value")
	default:
		c.pv.used[names[0]] = true
	}
}
