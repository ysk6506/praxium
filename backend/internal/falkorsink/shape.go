package falkorsink

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The names this export gives, besides the names of the model: the id of an object or a link is the property praxium_id, the display
// name of an object praxium_name. A property of the model never starts with praxium_ (its names are snake_case, org. or ext.).
const (
	propID      = "praxium_id"
	propDisplay = "praxium_name"
)

// typeShape is what is worked out once for an object type: its label in backticks and its volatile properties that may be copied.
type typeShape struct {
	label    string
	volatile []model.Property
}

// shaper turns the rows of a KG into nodes and relationships by the model.
type shaper struct {
	reg    *model.Registry
	shapes map[int]*typeShape
	links  map[int]string
}

func newShaper(reg *model.Registry) *shaper {
	return &shaper{reg: reg, shapes: map[int]*typeShape{}, links: map[int]string{}}
}

// typeOf is the shape of the object type of a number.
func (s *shaper) typeOf(no int) (*typeShape, error) {
	if t, ok := s.shapes[no]; ok {
		return t, nil
	}
	ot, ok := s.reg.ObjectTypeByNo(no)
	if !ok {
		return nil, kernel.Errorf(CodeModel, "the model has no object type of the number %d", no)
	}
	label, err := quoteName(ot.Name)
	if err != nil {
		return nil, err
	}
	t := &typeShape{label: label}
	for _, p := range s.reg.EffectiveProperties(ot.ID) {
		if p.EffectiveHistory() == model.HistoryVolatile && p.EffectiveSensitivity() == model.SensitivityOpen {
			t.volatile = append(t.volatile, p)
		}
	}
	s.shapes[no] = t
	return t, nil
}

// linkLabel is the relationship type of a link type number, in backticks.
func (s *shaper) linkLabel(no int) (string, error) {
	if l, ok := s.links[no]; ok {
		return l, nil
	}
	lt, ok := s.reg.LinkTypeByNo(no)
	if !ok {
		return "", kernel.Errorf(CodeModel, "the model has no link type of the number %d", no)
	}
	l, err := quoteName(lt.Name)
	if err != nil {
		return "", err
	}
	s.links[no] = l
	return l, nil
}

// object is the node of a row: its label and its properties, volatile values included when the snapshot carries them. A property
// whose sensitivity is above open is not copied: the graph has no access control of the KG's (ADR-0012).
func (s *shaper) object(ctx context.Context, snap graph.Snapshot, row graph.ObjectRow) (*typeShape, map[string]any, error) {
	t, err := s.typeOf(row.TypeNo)
	if err != nil {
		return nil, nil, err
	}
	props := map[string]any{propID: row.ID.String()}
	if row.Name != "" {
		props[propDisplay] = row.Name
	}
	s.attrs(props, row.Attrs)
	for _, p := range t.volatile {
		v, ok, err := snap.Volatile(ctx, row.ID, p.AttrNo)
		if err != nil {
			return nil, nil, err
		}
		if ok {
			s.put(props, p, v.Value)
		}
	}
	return t, props, nil
}

// link is the relationship of a row: its type and its properties.
func (s *shaper) link(row graph.LinkRow) (string, map[string]any, error) {
	label, err := s.linkLabel(row.TypeNo)
	if err != nil {
		return "", nil, err
	}
	props := map[string]any{propID: row.ID.String()}
	s.attrs(props, row.Attrs)
	return label, props, nil
}

func (s *shaper) attrs(props map[string]any, attrs map[int]graph.Attr) {
	for no, a := range attrs {
		ref, ok := s.reg.PropertyByNo(no)
		if !ok { // a number the model does not know (the model is older than the row): passed over
			continue
		}
		s.put(props, ref.Property, a.Value)
	}
}

// put writes the value of a property as the properties of the node: a scalar as it is (a number as a number, with its unit in a property
// of its own named <name>_unit; a time as its text), a list of scalars as a list, a map or a list of more as JSON text. A value that is
// not there writes nothing.
func (s *shaper) put(props map[string]any, p model.Property, v any) {
	if v == nil || p.EffectiveSensitivity() != model.SensitivityOpen || !propName.MatchString(p.Name) {
		return
	}
	base := model.BaseString
	if vt, ok := s.reg.ValueType(p.ValueType); ok {
		base = vt.Base
	}
	switch base {
	case model.BaseNumber, model.BaseQuantity, model.BaseInteger:
		unit := p.Unit
		if m, ok := v.(map[string]any); ok {
			if u, ok := m["unit"].(string); ok {
				unit = u
			}
			v = m["value"]
		}
		if n, ok := number(v); ok {
			props[p.Name] = n
			if base == model.BaseQuantity && unit != "" {
				props[p.Name+"_unit"] = unit
			}
			return
		}
	}
	props[p.Name] = scalar(v)
}

// number is a value that is a number as int64 or float64: a decimal text is read, an integer stays one.
func number(v any) (any, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case string:
		if n, err := strconv.ParseInt(x, 10, 64); err == nil {
			return n, true
		}
		if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, true
		}
	}
	return nil, false
}

// scalar is a value the way a property of a node holds it. A list stays a list only when every element is a string, or every one is a
// boolean, or every one an integer: a list of mixed types is not one a graph can be asked about the same way, and servers differ in whether
// they take it, so it is kept as JSON text like a map is.
func scalar(v any) any {
	switch x := v.(type) {
	case string, bool, int64:
		return x
	case []any:
		if sameKind(x) {
			return x
		}
	}
	return asJSON(v)
}

// sameKind says whether the elements of a list are all strings, all booleans or all integers (an empty list is).
func sameKind(list []any) bool {
	for _, e := range list {
		switch e.(type) {
		case string:
			if _, ok := list[0].(string); !ok {
				return false
			}
		case bool:
			if _, ok := list[0].(bool); !ok {
				return false
			}
		case int64:
			if _, ok := list[0].(int64); !ok {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func asJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
