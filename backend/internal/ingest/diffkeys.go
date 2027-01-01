package ingest

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/model"
)

// KeptKey is an identity key as the difference reads it of an object: Name is what the rows of the decisions call it (an identifier scheme, or the properties joined
// by "+") and Parts are where the object keeps the properties. A key with no part is an identifier scheme.
type KeptKey struct {
	Name  string        `json:"name"`
	Parts []KeptKeyPart `json:"parts,omitempty"`
}

// KeptKeyPart is one property of a key.
type KeptKeyPart struct {
	AttrNo    int               `json:"attr_no"`
	ValueType model.ValueTypeID `json:"value_type"`
}

// keptKeys are the keys of the types whose values a merge keeps. Only an open property may be a key (ADR-0113), and a key with another is not kept even so: the history
// shows what is kept to whoever reads the two objects.
func keptKeys(reg *model.Registry) map[int][]KeptKey {
	out := map[int][]KeptKey{}
	for _, t := range reg.ObjectTypes() {
		props := map[model.PropertyID]model.Property{}
		for _, p := range reg.EffectiveProperties(t.ID) {
			props[p.ID] = p
		}
		seen := map[string]bool{}
		add := func(k KeptKey) {
			if k.Name != "" && !seen[k.Name] {
				seen[k.Name], out[t.TypeNo] = true, append(out[t.TypeNo], k)
			}
		}
		for _, k := range reg.IdentityKeys(t.ID) {
			add(KeptKey{Name: k.Scheme.String()})
			add(propertyKey(k, props))
		}
	}
	return out
}

// propertyKey is the key of the properties of an identity key, with no name when it has none or one of them is not open.
func propertyKey(k model.IdentityKey, props map[model.PropertyID]model.Property) KeptKey {
	var names []string
	var out KeptKey
	for _, c := range k.Components {
		if c.Property.String() == "" {
			continue
		}
		p, ok := props[c.Property]
		if !ok || p.EffectiveSensitivity() != model.SensitivityOpen {
			return KeptKey{}
		}
		names = append(names, c.Property.String())
		out.Parts = append(out.Parts, KeptKeyPart{AttrNo: p.AttrNo, ValueType: p.ValueType})
	}
	out.Name = strings.Join(names, "+")
	return out
}
