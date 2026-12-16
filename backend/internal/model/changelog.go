package model

import (
	"bytes"
	"encoding/json"
	"io"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// VersionChangeClass is the class of a step between two versions of the standard model (ADR-0243 decision B).
type VersionChangeClass string

// The classes of a change between two versions of the standard model.
const (
	// VersionAdded is a definition, a binding, a property or an enum value that was not there.
	VersionAdded VersionChangeClass = "added"
	// VersionCompatible is a change a reader of the older version still reads (a label, a new optional field, a status that goes from
	// active to deprecated with a successor).
	VersionCompatible VersionChangeClass = "compatible"
	// VersionBreaking is a change that leaves what was stored unreadable or means something else: a definition that is gone, an
	// identity key, a link meaning, a value type, a unit or a number that changed, an enum value that was taken away.
	VersionBreaking VersionChangeClass = "breaking"
)

// VersionChange is one difference between two versions of the standard model.
type VersionChange struct {
	Class  VersionChangeClass
	Kind   string // object_type, link_type, binding, property, trait, enum_value, identity_key, scheme, action_type
	ID     string
	Detail string
}

// ClassifyVersions compares an older and a newer standard model and lists every difference with its class. A standard model that only
// adds has no breaking change (the check of REQ-1550). Names, display names and descriptions are labels and are not compared.
func ClassifyVersions(older, newer Definitions) []VersionChange {
	d := &differ{}
	d.types(older, newer)
	d.links(older, newer)
	d.traits(older, newer)
	d.schemes(older, newer)
	d.actions(older, newer)
	return d.out
}

// Breaking reports the changes of class breaking.
func Breaking(changes []VersionChange) []VersionChange {
	var out []VersionChange
	for _, c := range changes {
		if c.Class == VersionBreaking {
			out = append(out, c)
		}
	}
	return out
}

type differ struct{ out []VersionChange }

func (d *differ) add(class VersionChangeClass, kind, id, detail string) {
	d.out = append(d.out, VersionChange{Class: class, Kind: kind, ID: id, Detail: detail})
}

// compare is the common walk over two sets by id: what is only in the newer is added, what is only in the older is breaking.
func compare[T any](d *differ, kind string, older, newer []T, id func(T) string, both func(o, n T)) {
	was := make(map[string]T, len(older))
	for _, o := range older {
		was[id(o)] = o
	}
	seen := make(map[string]bool, len(newer))
	for _, n := range newer {
		seen[id(n)] = true
		if o, ok := was[id(n)]; ok {
			both(o, n)
		} else {
			d.add(VersionAdded, kind, id(n), "")
		}
	}
	for _, o := range older {
		if !seen[id(o)] {
			d.add(VersionBreaking, kind, id(o), "the definition is gone")
		}
	}
}

func (d *differ) types(older, newer Definitions) {
	compare(d, "object_type", older.ObjectTypes, newer.ObjectTypes, func(t ObjectType) string { return t.ID.String() }, func(o, n ObjectType) {
		id := n.ID.String()
		if o.Layer != n.Layer || o.Parent != n.Parent || o.Namespace != n.Namespace {
			d.add(VersionBreaking, "object_type", id, "layer, parent or namespace changed")
		}
		if o.TypeNo != n.TypeNo {
			d.add(VersionBreaking, "object_type", id, "type number changed")
		}
		d.keys(id, o.IdentityKeys, n.IdentityKeys)
		d.props("object_type "+id, o.Properties, n.Properties)
		if statusOf(o.Status) != statusOf(n.Status) {
			d.add(VersionCompatible, "object_type", id, "status changed")
		}
		for _, tr := range o.Traits {
			if !hasTrait(n.Traits, tr) {
				d.add(VersionBreaking, "object_type", id, "trait "+tr.String()+" taken away")
			}
		}
		for _, tr := range n.Traits {
			if !hasTrait(o.Traits, tr) {
				d.add(VersionAdded, "trait_on_type", id, tr.String())
			}
		}
	})
}

func hasTrait(list []TraitID, id TraitID) bool {
	for _, t := range list {
		if t == id {
			return true
		}
	}
	return false
}

// keys: the identity keys of the older version are the first keys of the newer, in the same order; keys may be added after them.
func (d *differ) keys(id string, older, newer []IdentityKey) {
	if len(newer) < len(older) {
		d.add(VersionBreaking, "identity_key", id, "an identity key is gone")
		return
	}
	for i := range older {
		if !sameKey(older[i], newer[i]) {
			d.add(VersionBreaking, "identity_key", id, "an identity key changed")
		}
	}
	for i := len(older); i < len(newer); i++ {
		d.add(VersionAdded, "identity_key", id, "")
	}
}

func sameKey(a, b IdentityKey) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

func (d *differ) props(owner string, older, newer []Property) {
	compare(d, "property", older, newer, func(p Property) string { return p.ID.String() }, func(o, n Property) {
		id := n.ID.String()
		if o.AttrNo != n.AttrNo || o.ValueType != n.ValueType || o.Unit != n.Unit || o.ChangeClass != n.ChangeClass {
			d.add(VersionBreaking, "property", id, "number, value type, unit or change class changed")
		}
		if o.Required != n.Required {
			d.add(VersionBreaking, "property", id, "required changed")
		}
		if o.EffectiveSensitivity() != n.EffectiveSensitivity() {
			d.add(VersionBreaking, "property", id, "sensitivity changed")
		}
		have := map[string]bool{}
		for _, v := range n.EnumValues {
			have[v] = true
		}
		for _, v := range o.EnumValues {
			if !have[v] {
				d.add(VersionBreaking, "enum_value", id, v+" taken away")
			}
		}
		if len(n.EnumValues) > len(o.EnumValues) {
			d.add(VersionAdded, "enum_value", id, "values added")
		}
	})
}

func (d *differ) links(older, newer Definitions) {
	compare(d, "link_type", older.LinkTypes, newer.LinkTypes, func(l LinkType) string { return l.ID.String() }, func(o, n LinkType) {
		id := n.ID.String()
		if o.Meaning != n.Meaning || o.LinkTypeNo != n.LinkTypeNo {
			d.add(VersionBreaking, "link_type", id, "meaning or number changed")
		}
		d.props("link_type "+id, o.Properties, n.Properties)
		compare(d, "binding", o.Bindings, n.Bindings, func(b Binding) string { return b.ID.String() }, func(ob, nb Binding) {
			ja, _ := json.Marshal(ob)
			jb, _ := json.Marshal(nb)
			if !bytes.Equal(ja, jb) {
				d.add(VersionBreaking, "binding", nb.ID.String(), "the binding changed")
			}
		})
	})
}

func (d *differ) traits(older, newer Definitions) {
	compare(d, "trait", older.Traits, newer.Traits, func(t Trait) string { return t.ID.String() }, func(o, n Trait) {
		d.props("trait "+n.ID.String(), o.Properties, n.Properties)
	})
}

func (d *differ) schemes(older, newer Definitions) {
	compare(d, "scheme", older.Schemes, newer.Schemes, func(s IdentifierScheme) string { return s.ID.String() }, func(o, n IdentifierScheme) {
		if o.Normalizer != n.Normalizer {
			d.add(VersionBreaking, "scheme", n.ID.String(), "normaliser changed")
		}
	})
}

func (d *differ) actions(older, newer Definitions) {
	compare(d, "action_type", older.ActionTypes, newer.ActionTypes, func(a ActionType) string { return a.ID.String() }, func(o, n ActionType) {
		if o.Mutates != n.Mutates || o.Reversibility != n.Reversibility || o.Disruption != n.Disruption || o.Physical != n.Physical {
			d.add(VersionBreaking, "action_type", n.ID.String(), "risk axes changed")
		}
	})
}

// Changelog is what each version of the standard model changed, written by hand next to the model (ADR-0243 decision B).
type Changelog struct {
	Versions []VersionRecord `json:"versions"`
}

// VersionRecord is one version in the changelog.
type VersionRecord struct {
	Version    int               `json:"version"`
	Summary    string            `json:"summary"`
	Added      []string          `json:"added,omitempty"`
	Renamed    []RenameRecord    `json:"renamed,omitempty"`
	Deprecated []DeprecateRecord `json:"deprecated,omitempty"`
	Compatible []string          `json:"compatible_change,omitempty"`
	Breaking   []string          `json:"breaking_change,omitempty"`
}

// RenameRecord is a definition that got another name; the old name is an alias until the API major named.
type RenameRecord struct {
	ID            string `json:"id"`
	OldName       string `json:"old_name"`
	AliasUntilAPI int    `json:"alias_until_api_major"`
}

// DeprecateRecord is a definition that went out of use with its successor (empty when there is none).
type DeprecateRecord struct {
	ID           string `json:"id"`
	SupersededBy string `json:"superseded_by,omitempty"`
}

// StandardChangelog reads the changelog that ships with the standard model and checks it: the versions count up from 1 without a gap
// and the last one is the model_version of the model.
func StandardChangelog() (Changelog, error) {
	var log Changelog
	data, err := standardFiles.ReadFile("standard/model_changelog.json")
	if err != nil {
		return log, kernel.Wrap(CodeDataInvalid, err, "cannot read model_changelog.json")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&log); err != nil {
		return log, kernel.Wrap(CodeDataInvalid, err, "model_changelog.json is not valid")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return log, kernel.Errorf(CodeDataInvalid, "model_changelog.json has text after the JSON value")
	}
	for i, v := range log.Versions {
		if v.Version != i+1 {
			return log, kernel.Errorf(CodeDataInvalid, "model_changelog.json: the version at place %d is %d, want %d", i+1, v.Version, i+1)
		}
	}
	return log, nil
}
