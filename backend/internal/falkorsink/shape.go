package falkorsink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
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

// SchemaVersion is the version of the shape of the graph (docs/design-docs/falkordb-graph-schema.md). It goes up when a label, a relationship
// type, a property or the form of a value changes in a way a Cypher query written against the graph can feel, and it is in the meta node.
const SchemaVersion = 1

// MetaLabel is the label of the meta node: one node in each graph that says which KG it is a copy of and up to which change.
const MetaLabel = "PraxiumGraph"

// typeShape is what is worked out once for an object type: its label in backticks, the labels of its ancestors (nearest first, also in
// backticks), the properties that get an index and its volatile properties that may be copied.
type typeShape struct {
	label    string
	extra    []string
	indexes  []labelIndex
	volatile []model.Property
}

// labelIndex is one index the export makes: a property of the nodes of a label.
type labelIndex struct{ label, prop string }

// shaper turns the rows of a KG into nodes and relationships by the model. max is the highest sensitivity that is copied.
type shaper struct {
	reg    *model.Registry
	max    model.Sensitivity
	shapes map[int]*typeShape
	links  map[int]string
}

func newShaper(reg *model.Registry) *shaper { return newShaperAt(reg, model.SensitivityOpen) }

func newShaperAt(reg *model.Registry, max model.Sensitivity) *shaper {
	if !max.Valid() {
		max = model.SensitivityOpen
	}
	return &shaper{reg: reg, max: max, shapes: map[int]*typeShape{}, links: map[int]string{}}
}

// allowed says whether a property of this sensitivity is copied: the graph has no access control of the KG's (ADR-0012), so what goes
// into it is cut by the highest sensitivity the graph store may hold (ADR-0207).
func (s *shaper) allowed(p model.Property) bool {
	return p.EffectiveSensitivity().Rank() <= s.max.Rank()
}

// copiedHash is a short hash of what a copy holds by the model: the version of the shape of the graph and, for each object type and link type, the
// names of the properties that are copied (those of a sensitivity the graph may hold). The graph keeps it in its meta node. A copy that finds another
// one there loads the graph again: the export sends the changes of the KG after a change number, and a change of the model that moves a property
// across the limit changes no object, so a value that was copied before it would stay in the graph (raised above the limit), or a value that was left
// out would never come (lowered below it).
func (s *shaper) copiedHash() string {
	var lines []string
	for _, ot := range s.reg.ObjectTypes() {
		for _, p := range s.reg.EffectiveProperties(ot.ID) {
			if s.allowed(p) && propName.MatchString(p.Name) {
				lines = append(lines, "o:"+ot.Name+"."+p.Name)
			}
		}
	}
	for _, lt := range s.reg.LinkTypes() {
		for _, p := range lt.Properties {
			if s.allowed(p) && propName.MatchString(p.Name) {
				lines = append(lines, "l:"+lt.Name+"."+p.Name)
			}
		}
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(fmt.Sprintf("schema %d\n%s", SchemaVersion, strings.Join(lines, "\n"))))
	return hex.EncodeToString(sum[:8])
}

// CopiedHashOf is the copiedHash a graph's meta node says when the graph holds what the model gives at the level max: the value the server compares
// with the graph's own, to know that a graph holds another set of properties than the one that is copied now (ADR-0217).
func CopiedHashOf(reg *model.Registry, max model.Sensitivity) string {
	return newShaperAt(reg, max).copiedHash()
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
	label, err := s.label(ot.Name)
	if err != nil {
		return nil, err
	}
	t := &typeShape{label: label}
	t.indexes = append(t.indexes, labelIndex{label, propID}, labelIndex{label, propDisplay})
	if err := s.addAncestors(t, ot.ID); err != nil {
		return nil, err
	}
	props := s.reg.EffectiveProperties(ot.ID)
	for _, p := range props {
		if p.EffectiveHistory() == model.HistoryVolatile && s.allowed(p) {
			t.volatile = append(t.volatile, p)
		}
	}
	t.indexes = append(t.indexes, s.keyIndexes(label, ot, props)...)
	s.shapes[no] = t
	return t, nil
}

// addAncestors gives the shape the labels of the ancestors of a type, and their indexes.
func (s *shaper) addAncestors(t *typeShape, id model.ObjectTypeID) error {
	for _, aid := range s.reg.Ancestors(id) {
		at, ok := s.reg.ObjectType(aid)
		if !ok {
			continue
		}
		al, err := s.label(at.Name)
		if err != nil {
			return err
		}
		t.extra = append(t.extra, al)
		t.indexes = append(t.indexes, labelIndex{al, propID}, labelIndex{al, propDisplay})
	}
	return nil
}

// keyIndexes are the indexes on the properties of the identity keys of the type: what a reader looks an object up by besides its id and its name.
func (s *shaper) keyIndexes(label string, ot model.ObjectType, props []model.Property) []labelIndex {
	var out []labelIndex
	seen := map[string]bool{}
	for _, key := range ot.IdentityKeys {
		for _, c := range key.Components {
			for _, p := range props {
				if c.Property.String() != "" && p.ID == c.Property && s.allowed(p) && propName.MatchString(p.Name) && !seen[p.Name] {
					seen[p.Name] = true
					out = append(out, labelIndex{label, p.Name})
				}
			}
		}
	}
	return out
}

// label is the name of a type of the model as a label: the name of the meta node is reserved.
func (s *shaper) label(name string) (string, error) {
	if name == MetaLabel {
		return "", kernel.Errorf(CodeModel, "%q is the label of the meta node of every graph and cannot be the name of a type", name)
	}
	return quoteName(name)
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
	if v == nil || !s.allowed(p) || !propName.MatchString(p.Name) {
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
