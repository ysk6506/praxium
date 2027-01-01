package ingest

import (
	"encoding/json"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The values of an identity key of properties that the attributes of a feed do not hold are on no object, and the identity history names the keys of an absorbed object
// (ADR-0266 decision 10). So such a record keeps them with its claims, under no scheme (the scheme "" and the number 0), which no identifier is decided from: the value
// of the claim is the JSON object of the properties and their values in the normal form.

// unheldKey is the value of the claim of a key the feed formed, empty for a key that needs none: a key of an identifier scheme or of a context, a key every property of
// which is an attribute of the feed, and a key with a property that is not open.
func unheldKey(pf preparedFeed, f scaleFormed) string {
	kp := pf.keys[f.ord].kp
	if kp.ctx != nil {
		return ""
	}
	held := true
	for _, p := range kp.parts {
		if p.kind != graph.PartProperty || p.hidden {
			return ""
		}
		held = held && slices.ContainsFunc(pf.fp.attrs, func(a attrPlan) bool { return a.prop.ID.String() == p.ref })
	}
	if held {
		return ""
	}
	values := map[string]string{}
	for _, p := range f.own {
		values[p.Ref] = p.Value
	}
	text, _ := json.Marshal(values) // a map of texts cannot fail to be written
	return string(text)
}
