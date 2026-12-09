package savedquery

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"time"
)

// Coerce takes a JSON value as the value of a param of its type and gives the Go value the executor binds: a string, an int64, a float64, a
// bool, and for a timestamp the text in UTC (RFC 3339, ending in Z).
func Coerce(p Param, v any) (any, error) {
	switch p.Type {
	case TypeString:
		if s, ok := v.(string); ok {
			return s, nil
		}
	case TypeInteger:
		return integer(v)
	case TypeNumber:
		if f, ok := float(v); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, nil
		}
	case TypeBoolean:
		if b, ok := v.(bool); ok {
			return b, nil
		}
	case TypeTimestamp:
		return timestamp(v)
	}
	return nil, fmt.Errorf("%v is not a %s", v, p.Type)
}

func integer(v any) (any, error) {
	switch x := v.(type) {
	case int:
		return int64(x), nil
	case int64:
		return x, nil
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return n, nil
		}
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return int64(x), nil
		}
	}
	return nil, fmt.Errorf("%v is not a whole number", v)
}

func float(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func timestamp(v any) (any, error) {
	s, ok := v.(string)
	if !ok {
		return nil, fmt.Errorf("%v is not a time", v)
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || s[len(s)-1] != 'Z' {
		return nil, fmt.Errorf("%q is not a time in UTC such as 2031-04-02T09:30:00Z", s)
	}
	return t.UTC().Format(time.RFC3339Nano), nil
}

func sameValue(p Param, a, b any) bool {
	x, err1 := Coerce(p, a)
	y, err2 := Coerce(p, b)
	return err1 == nil && err2 == nil && x == y
}

// unknownParams says the values of a call that the query has no param for.
func unknownParams(byName map[string]Param, given map[string]any) []Problem {
	keys := make([]string, 0, len(given))
	for k := range given {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var ps []Problem
	for _, k := range keys {
		if _, ok := byName[k]; !ok {
			ps = append(ps, problem("/params/"+k, CodeValue, "the query has no param %s", k))
		}
	}
	return ps
}

// Args makes the arguments of the executor from the values a call gives: the declared params in the order of the placeholders. A value that
// is not given is the default, or is missing when the param is required, or is null. A value the doc does not name, the wrong type, and a value
// outside the list of values are problems of the call, told with the name of the param.
func (d Doc) Args(names []string, given map[string]any) ([]any, []Problem) {
	byName := map[string]Param{}
	for _, p := range d.Params {
		byName[p.Name] = p
	}
	ps := unknownParams(byName, given)
	args := make([]any, len(names))
	for i, n := range names {
		p := byName[n]
		v, ok := given[n]
		if !ok || v == nil {
			v = p.Default
		}
		if v == nil {
			if p.Required {
				ps = append(ps, problem("/params/"+n, CodeRequired, "the param %s is required", n))
			}
			continue
		}
		got, err := Coerce(p, v)
		switch {
		case err != nil:
			ps = append(ps, problem("/params/"+n, CodeValue, "%s", err.Error()))
		case len(p.Values) > 0 && !inValues(p, got):
			ps = append(ps, problem("/params/"+n, CodeValue, "the param %s is one of %v", n, p.Values))
		default:
			args[i] = got
		}
	}
	return args, ps
}

func inValues(p Param, v any) bool {
	for _, x := range p.Values {
		if sameValue(p, x, v) {
			return true
		}
	}
	return false
}

// sample is a value that fits the param, for the preparation of the query: the default, the first of the list of values, else a plain value of
// the type.
func (p Param) sample() any {
	if p.Default != nil {
		if v, err := Coerce(p, p.Default); err == nil {
			return v
		}
	}
	if len(p.Values) > 0 {
		if v, err := Coerce(p, p.Values[0]); err == nil {
			return v
		}
	}
	switch p.Type {
	case TypeInteger:
		return int64(0)
	case TypeNumber:
		return float64(0)
	case TypeBoolean:
		return false
	case TypeTimestamp:
		return "1970-01-01T00:00:00Z"
	}
	return "x"
}
