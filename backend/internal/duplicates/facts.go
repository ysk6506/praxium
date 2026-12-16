package duplicates

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Facts reads the facts of the objects of a snapshot for the judgement of the model.
type Facts struct {
	reg          *model.Registry
	idents       Identifiers
	placeholders map[string]bool
}

// Identifiers gives the identifiers an object holds, for the keys that are identifier schemes. A snapshot that is an IdentifierLister gives them; a caller that
// has the objects somewhere else (the objects a trial would make) gives its own.
type Identifiers func(ctx context.Context, id graph.ObjectID) ([]graph.IdentifierRecord, error)

// NewFacts makes the reader of facts. A value that any scheme of the model lists as a placeholder (a blank a maker left, such as the UUID of
// all zeros) never counts as a fact, whatever key it is the value of.
func NewFacts(reg *model.Registry, snap graph.Snapshot) *Facts {
	var idents Identifiers
	if l, ok := snap.(graph.IdentifierLister); ok {
		idents = l.IdentifiersOf
	}
	return NewFactsWith(reg, idents)
}

// NewFactsWith makes the reader of facts over a source of identifiers of its own (nil is none: the keys that are identifier schemes have no value).
func NewFactsWith(reg *model.Registry, idents Identifiers) *Facts {
	f := &Facts{reg: reg, idents: idents, placeholders: map[string]bool{"": true}}
	for _, s := range reg.IdentifierSchemes() {
		for _, v := range s.PlaceholderValues {
			f.placeholders[strings.ToLower(v)] = true
		}
	}
	return f
}

// Of gives the facts of an object: the values of the keys of the lines and of the signs of the judge of its type.
func (f *Facts) Of(ctx context.Context, j model.IdentityJudge, row graph.ObjectRow) (model.IdentityFacts, error) {
	out := model.IdentityFacts{Keys: map[string][]string{}, Evidence: map[string][]string{}}
	for _, line := range j.Groups {
		for _, key := range line {
			if _, done := out.Keys[key]; done {
				continue
			}
			vals, err := f.values(ctx, row, key)
			if err != nil {
				return out, err
			}
			out.Keys[key] = vals
		}
	}
	for _, ev := range j.Evidence {
		var all []string
		for _, key := range ev.Keys {
			vals, err := f.values(ctx, row, key)
			if err != nil {
				return out, err
			}
			all = append(all, vals...)
		}
		out.Evidence[ev.ID] = all
	}
	return out, nil
}

// values are the values a key has on an object. A key is the name, an identifier scheme, a property or several properties joined by "+".
func (f *Facts) values(ctx context.Context, row graph.ObjectRow, key string) ([]string, error) {
	switch {
	case key == model.EvidenceName:
		return f.keep(row.Name), nil
	case strings.HasPrefix(key, "is."):
		return f.identifiers(ctx, row.ID, key)
	}
	parts := strings.Split(key, "+")
	cols := make([][]string, len(parts))
	for i, p := range parts {
		v, err := f.property(row, p)
		if err != nil {
			return nil, err
		}
		if len(v) == 0 {
			return nil, nil
		}
		cols[i] = v
	}
	if len(parts) == 1 {
		return cols[0], nil
	}
	return joinColumns(cols), nil
}

// joinColumns makes the composite values of the parts of a key (the product of what each part has).
func joinColumns(cols [][]string) []string {
	out := []string{""}
	for i, col := range cols {
		var next []string
		for _, head := range out {
			for _, v := range col {
				if i == 0 {
					next = append(next, v)
				} else {
					next = append(next, model.JoinKeyValue(head, v))
				}
			}
		}
		out = next
	}
	return out
}

func (f *Facts) property(row graph.ObjectRow, id string) ([]string, error) {
	pid, err := kernel.ParseID[model.PropertyKind](id)
	if err != nil {
		return nil, fmt.Errorf("the key part %q is no property id: %w", id, err)
	}
	ref, ok := f.reg.Property(pid)
	if !ok {
		return nil, fmt.Errorf("the model has no property %q", id)
	}
	attr, ok := row.Attrs[ref.Property.AttrNo]
	if !ok || attr.Value == nil {
		return nil, nil
	}
	var raw []string
	switch v := attr.Value.(type) {
	case string:
		raw = []string{v}
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				raw = append(raw, s)
			}
		}
	default:
		raw = []string{fmt.Sprint(v)}
	}
	var out []string
	for _, s := range raw {
		if n, err := model.NormalizeValue(ref.Property.ValueType, s); err == nil {
			s = n
		}
		out = append(out, f.keep(s)...)
	}
	return out, nil
}

func (f *Facts) identifiers(ctx context.Context, id graph.ObjectID, scheme string) ([]string, error) {
	if f.idents == nil {
		return nil, nil
	}
	recs, err := f.idents(ctx, id)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range recs {
		if r.Scheme == scheme {
			out = append(out, f.keep(r.Value)...)
		}
	}
	sort.Strings(out)
	return out, nil
}

// keep drops a value that never identifies anything.
func (f *Facts) keep(v string) []string {
	if f.placeholders[strings.ToLower(strings.TrimSpace(v))] {
		return nil
	}
	return []string{v}
}
