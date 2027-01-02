package ingest

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// A key of the model may be made of properties and also name an identifier scheme (a BMC by its MAC address, a storage volume by its WWN):
// the value of the property is an identifier of that scheme. The development loader forms such a key of the properties alone (adapter.devload,
// formKey), so an object keyed by it has the id that key gives. The new flow writes the key the same way (ADR-0138): a key of the mapping that
// names the scheme and lists the components stands for the model's key of that scheme and those properties, and its parts are the
// properties, so the signature, the index and the id are the loader's. The scheme says which key of the model it is and claims nothing (the
// identifiers of a feed are its own list). The current compile refuses a key that names both, as before.

// schemePropertyKey checks a key that names a scheme and lists the properties after it.
func (p *Plan) schemePropertyKey(fp *feedPlan, im IdentityMap, at string, registry []model.IdentityKey, props map[string]model.Property) (keyPlan, bool) {
	if im.Column != "" || hasContextComponent(im) {
		p.errs.add(ecMapIdentForm, at, Params{"feed": fp.feed.ID},
			"feed %s: an identity key that names a scheme and lists components reads the columns of its components, and has no column and no context of its own", fp.feed.ID)
		return keyPlan{}, false
	}
	var sch model.IdentifierScheme
	found := fp.typeOK
	if fp.typeOK {
		var ok bool
		if sch, ok = p.reg.IdentifierSchemeByName(im.Scheme); !ok {
			found = false
			p.errs.add(ecMapIdentScheme, at+ptr("scheme"), Params{"feed": fp.feed.ID, "scheme": im.Scheme, "schemes": p.reg.IdentifierSchemeNames()},
				"feed %s: %q is no identifier scheme of the model. %s", fp.feed.ID, im.Scheme, p.schemesHint(fp))
		}
	}
	names, parts, propsOK, columnsOK := p.propertyParts(fp, im, at, props)
	if !found || !propsOK {
		return keyPlan{}, false
	}
	for ord, k := range registry {
		if k.Scheme == sch.ID && p.sameProperties(k, names) {
			return keyPlan{name: keyName(im, im.Scheme+" "+fmt.Sprint(names)), priority: im.Priority, parts: parts, modelOrd: ord, strong: k.Strength == model.IdentityStrong}, columnsOK
		}
	}
	p.errs.add(ecMapIdentNotKey, at+ptr("scheme"), Params{"feed": fp.feed.ID, "scheme": im.Scheme, "type": fp.typ.Name},
		"feed %s: type %s has no identity key of the scheme %s and the properties %s, in that order. %s", fp.feed.ID, fp.typ.Name, im.Scheme, strings.Join(names, ", "), p.keysHint(fp))
	return keyPlan{}, false
}

// propertyParts reads the components of a key as properties of the type read from columns: their names and parts, whether every property
// was found, and whether every column is the dataset's. Each mistake is told.
func (p *Plan) propertyParts(fp *feedPlan, im IdentityMap, at string, props map[string]model.Property) ([]string, []keyPart, bool, bool) {
	names := make([]string, len(im.Components))
	parts := make([]keyPart, len(im.Components))
	found, columnsOK := true, true
	for i, c := range im.Components {
		cat := at + ptr("components", i)
		pr, ok := p.componentProperty(fp, c, cat, props)
		found = found && ok
		if fp.colsOK && !slices.Contains(fp.cols, c.Column) {
			columnsOK = false
			p.errs.add(ecMapIdentCompColumn, cat+ptr("column"), Params{"feed": fp.feed.ID, "property": c.Property, "column": c.Column, "columns": fp.cols},
				"feed %s: identity component %s reads column %q, which the dataset lacks; its columns are: %s", fp.feed.ID, c.Property, c.Column, columnList(fp.cols))
		}
		names[i] = c.Property
		parts[i] = keyPart{kind: graph.PartProperty, ref: pr.ID.String(), vt: pr.ValueType, column: c.Column, hidden: pr.EffectiveSensitivity() != model.SensitivityOpen}
	}
	return names, parts, found, columnsOK
}
