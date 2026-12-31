package ingest

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The compile of the new ingestion flow (ADR-0086) reads what the current one refuses: an identity key that begins with
// a context component, the key of an object that is unique only inside its parent. Everything else of a mapping is
// checked by the same functions as before; this file adds the context component and the codes of its errors.

// MaxContextDepth is how many parents may nest in a context key: the parent's key may itself begin with a context
// component, and so on up to this many levels (4, a starting value).
const MaxContextDepth = 4

// MaxKeyContexts is how many contexts one key may begin with: a key of an object that is unique only inside two or three parents at once
// (a limit unique inside the scheduler that holds it and the project it applies to, ADR-0262) has one context component for each. The
// first parent is the context number the identification index keeps; the others are mixed into the signature of the key by their ids.
// A key that is the parent's key of another key has one context at most.
const MaxKeyContexts = graph.MaxKeyContexts

// ctxPlan is a context component after the check: the link type that leads from the object to its parent, the
// parent's object type and the identity key the child's row gives for the parent (which may have a context of its own).
type ctxPlan struct {
	link   model.LinkType
	parent model.ObjectType
	key    keyPlan
}

var scaleCodeTable []*errCode

// regScale adds a code of the new flow to its own table. The codes of the current flow are in codeTable and a test of
// that table runs the current compile only, so the codes the new compile adds are kept apart.
func regScale(code string, k kernel.Code, meaning, params string) *errCode {
	ec := &errCode{code: code, kernel: k, doc: "mapping", meaning: meaning}
	if params != "" {
		ec.params = strings.Split(params, ",")
	}
	scaleCodeTable = append(scaleCodeTable, ec)
	return ec
}

// ScaleErrorCodes is the table of the codes only the compile of the new flow gives, sorted by code.
func ScaleErrorCodes() []ErrorCode {
	out := make([]ErrorCode, 0, len(scaleCodeTable))
	for _, ec := range scaleCodeTable {
		out = append(out, ErrorCode{Code: ec.code, Kernel: ec.kernel, Document: ec.doc, Meaning: ec.meaning, Params: append([]string{}, ec.params...)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

var (
	ecScaleCtxShape      = regScale("mapping.identity.context_component_invalid", kernel.CodeInvalidValue, "A context component is not among the first components of its key, has no parent, or also names a property or a column, or a key has more contexts than a mapping may write.", "feed,reason")
	ecScaleCtxLink       = regScale("mapping.identity.context_unknown_link_type", kernel.CodeInvalidValue, "The link type of a context component is not one of the model.", "feed,link_type,suggestions")
	ecScaleCtxParentType = regScale("mapping.identity.context_unknown_parent_type", kernel.CodeInvalidValue, "The parent object type of a context component is not one of the model.", "feed,object_type,suggestions")
	ecScaleCtxBinding    = regScale("mapping.identity.context_link_not_allowed", kernel.CodeInvalidValue, "The link type of a context component does not allow a link from the object type to its parent type.", "feed,link_type,from_type,to_type")
	ecScaleCtxDepth      = regScale("mapping.identity.context_too_deep", kernel.CodeInvalidValue, "Parents nest deeper than a mapping may write.", "feed,limit")
	ecScaleSetKey        = regScale("mapping.identity.set_key_unsupported", kernel.CodeUnsupported, "The identity keys of the object type name a set of objects, which a mapping cannot write in this build.", "feed,type")
	ecScaleLinkDup       = regScale("mapping.link.duplicates_context", kernel.CodeInvalidValue, "A link definition makes the link that the context component of the same feed already makes.", "link,feed,link_type")
)

// CompileScale is Compile for the new flow: it also reads identity keys that begin with a context component (REQ-639).
// A definition the current Compile accepts gives the same plan here; the current Compile still refuses a context key.
func CompileScale(reg *model.Registry, src Source, m Mapping) (*Plan, error) {
	return compile(reg, src, m, true)
}

func hasContextComponent(im IdentityMap) bool {
	return slices.ContainsFunc(im.Components, func(c KeyComponent) bool { return c.Context != "" || c.Parent != nil })
}

// onlySetKeys tells whether every key the model gives a type names a set of objects, so that no mapping could identify it.
func (p *Plan) onlySetKeys(registry []model.IdentityKey) bool {
	if len(registry) == 0 {
		return false
	}
	return !slices.ContainsFunc(registry, func(k model.IdentityKey) bool {
		return !slices.ContainsFunc(k.Components, func(c model.KeyComponent) bool { return c.Set })
	})
}

// contextKey checks a key whose first components are contexts (one, or up to MaxKeyContexts): the contexts themselves, then the properties
// after them.
func (p *Plan) contextKey(fp *feedPlan, im IdentityMap, at string, registry []model.IdentityKey, props map[string]model.Property) (keyPlan, bool) {
	n, shapeOK := p.checkContextShape(fp, im, at)
	if !shapeOK {
		return keyPlan{}, false
	}
	var ctxs []*ctxPlan
	ctxsOK := true
	for i := 0; i < n; i++ {
		ctx, ok := p.compileContext(fp, im.Components[i], at+ptr("components", i))
		ctxsOK = ctxsOK && ok
		ctxs = append(ctxs, ctx)
	}
	parts, names, partsOK := p.contextRest(fp, im.Components[n:], at, props, n)
	if !ctxsOK || !partsOK || !fp.typeOK {
		return keyPlan{}, false
	}
	links := make([]model.LinkTypeID, n)
	label := make([]string, 0, n+len(names))
	for i, c := range ctxs {
		links[i] = c.link.ID
		label = append(label, "context "+c.link.Name)
	}
	label = append(label, names...)
	for ord, k := range registry {
		if k.Scheme.IsZero() && p.sameContextKey(k, links, names) {
			return keyPlan{name: keyName(im, fmt.Sprint(label)), priority: im.Priority, parts: parts, modelOrd: ord, strong: k.Strength == model.IdentityStrong, ctx: ctxs[0], more: ctxs[1:]}, true
		}
	}
	if p.onlySetKeys(registry) {
		p.errs.add(ecScaleSetKey, at+ptr("components"), Params{"feed": fp.feed.ID, "type": fp.typ.Name},
			"feed %s: the identity keys of type %s name a set of objects, which a mapping cannot write in this build", fp.feed.ID, fp.typ.Name)
		return keyPlan{}, false
	}
	p.errs.add(ecMapIdentNoKey, at+ptr("components"), Params{"feed": fp.feed.ID, "type": fp.typ.Name, "properties": names},
		"feed %s: type %s has no identity key made of the contexts %v and the properties %v, in that order. The identity keys of %s are: %s",
		fp.feed.ID, fp.typ.Name, label[:n], names, fp.typ.Name, strings.Join(p.reg.DescribeIdentityKeys(fp.typ.ID), "; "))
	return keyPlan{}, false
}

// checkContextShape checks the form of the components of a key that has contexts: the contexts are the first components of the key (as
// many as MaxKeyContexts at most, and one in the key of a parent), each has a parent, and none names a property or a column of its own.
// It gives how many contexts there are.
func (p *Plan) checkContextShape(fp *feedPlan, im IdentityMap, at string) (int, bool) {
	bad := func(i int, reason string) (int, bool) {
		p.errs.add(ecScaleCtxShape, at+ptr("components", i), Params{"feed": fp.feed.ID, "reason": reason},
			"feed %s: %s", fp.feed.ID, reason)
		return 0, false
	}
	n := leadingContexts(im.Components)
	for i := n; i < len(im.Components); i++ {
		if isContextComponent(im.Components[i]) {
			return bad(i, "the context components of a key are its first components, before every property")
		}
	}
	limit := MaxKeyContexts
	if p.depth > 0 {
		limit = 1
	}
	if n > limit {
		return bad(limit, fmt.Sprintf("a key has at most %d context components (the key of a parent, one)", limit))
	}
	for i := 0; i < n; i++ {
		if reason := contextShapeProblem(im.Components[i]); reason != "" {
			return bad(i, reason)
		}
	}
	return n, true
}

// isContextComponent says whether a component is written as a context (it has a link type or a parent).
func isContextComponent(c KeyComponent) bool { return c.Context != "" || c.Parent != nil }

// leadingContexts counts the components at the head of a key that are contexts.
func leadingContexts(cs []KeyComponent) int {
	n := 0
	for n < len(cs) && isContextComponent(cs[n]) {
		n++
	}
	return n
}

// contextShapeProblem says what is wrong with the form of a context component, or nothing.
func contextShapeProblem(c KeyComponent) string {
	switch {
	case c.Context == "" || c.Parent == nil:
		return "a context component has a context (the link type) and a parent (its object type and identity)"
	case c.Property != "" || c.Column != "":
		return "a context component names a link type and a parent, and no property or column"
	}
	return ""
}

// compileContext checks a context component: the link type, the parent type, that the model lets the type link to the
// parent through that link type, and the identity key of the parent.
func (p *Plan) compileContext(fp *feedPlan, c KeyComponent, at string) (*ctxPlan, bool) {
	ok := true
	lt, ltOK := p.reg.LinkTypeByName(c.Context)
	if !ltOK {
		ok = false
		names := linkTypeNames(p.reg)
		p.errs.add(ecScaleCtxLink, at+ptr("context"), Params{"feed": fp.feed.ID, "link_type": c.Context, "suggestions": nonNil(Similar(c.Context, names))},
			"feed %s: %q is no link type of the model%s", fp.feed.ID, c.Context, p.didYouMean(c.Context, names, "praxium types list --kind link --all"))
	}
	pt, ptOK := p.reg.ObjectTypeByName(c.Parent.ObjectType)
	if !ptOK {
		ok = false
		names := objectTypeNames(p.reg)
		p.errs.add(ecScaleCtxParentType, at+ptr("parent", "object_type"), Params{"feed": fp.feed.ID, "object_type": c.Parent.ObjectType, "suggestions": nonNil(Similar(c.Parent.ObjectType, names))},
			"feed %s: %q is no object type of the model%s", fp.feed.ID, c.Parent.ObjectType, p.didYouMean(c.Parent.ObjectType, names, "praxium types list --all"))
	}
	if ltOK && ptOK && fp.typeOK {
		if _, allowed := p.reg.BindingFor(fp.typ.ID, pt.ID, lt.ID); !allowed {
			ok = false
			p.errs.add(ecScaleCtxBinding, at+ptr("context"), Params{"feed": fp.feed.ID, "link_type": lt.Name, "from_type": fp.typ.Name, "to_type": pt.Name},
				"feed %s: %s does not allow a link from %s to its parent %s", fp.feed.ID, lt.Name, fp.typ.Name, pt.Name)
		}
	}
	if p.depth >= MaxContextDepth {
		p.errs.add(ecScaleCtxDepth, at+ptr("parent"), Params{"feed": fp.feed.ID, "limit": MaxContextDepth},
			"feed %s: parents nest deeper than %d levels", fp.feed.ID, MaxContextDepth)
		return nil, false
	}
	pk, pkOK := p.parentKey(fp, pt, ptOK, c.Parent.Identity, at+ptr("parent", "identity"))
	if !ok || !pkOK {
		return nil, false
	}
	return &ctxPlan{link: lt, parent: pt, key: pk}, true
}

// parentKey checks the identity key of a parent as the child's row gives it, by the same functions as the key of a
// feed: the parent is a type of its own whose columns are those of the dataset of the feed.
func (p *Plan) parentKey(fp *feedPlan, pt model.ObjectType, ptOK bool, im IdentityMap, at string) (keyPlan, bool) {
	if !ptOK {
		return keyPlan{}, false
	}
	parent := &feedPlan{feed: fp.feed, typ: pt, typeOK: true, cols: fp.cols, colsOK: fp.colsOK}
	p.depth++
	defer func() { p.depth-- }()
	return p.keyFor(parent, im, at, p.reg.IdentityKeys(pt.ID), propertiesByName(p.reg, pt))
}

// contextRest checks the components after the context: properties of the type read from columns. It returns their
// parts and names; whether the type has such a key is asked by the caller.
func (p *Plan) contextRest(fp *feedPlan, comps []KeyComponent, at string, props map[string]model.Property, first int) ([]keyPart, []string, bool) {
	names := make([]string, len(comps))
	parts := make([]keyPart, len(comps))
	ok := fp.typeOK
	for i, c := range comps {
		cat := at + ptr("components", i+first)
		pr, found := p.componentProperty(fp, c, cat, props)
		ok = ok && found
		if fp.colsOK && !slices.Contains(fp.cols, c.Column) {
			ok = false
			p.errs.add(ecMapIdentCompColumn, cat+ptr("column"), Params{"feed": fp.feed.ID, "property": c.Property, "column": c.Column, "columns": fp.cols},
				"feed %s: identity component %s reads column %q, which the dataset lacks; its columns are: %s", fp.feed.ID, c.Property, c.Column, columnList(fp.cols))
		}
		names[i] = c.Property
		parts[i] = keyPart{kind: graph.PartProperty, ref: pr.ID.String(), vt: pr.ValueType, column: c.Column}
	}
	return parts, names, ok
}

// sameContextKey tells whether the model's key is contexts through these link types, in this order, and then exactly these properties.
func (p *Plan) sameContextKey(k model.IdentityKey, links []model.LinkTypeID, names []string) bool {
	n := len(links)
	if len(k.Components) != len(names)+n {
		return false
	}
	for i, l := range links {
		if k.Components[i].Context != l || k.Components[i].Set {
			return false
		}
	}
	for i, c := range k.Components[n:] {
		if c.Property.IsZero() {
			return false
		}
		ref, ok := p.reg.Property(c.Property)
		if !ok || ref.Property.Name != names[i] {
			return false
		}
	}
	return true
}

// checkContextLinks refuses a link definition that makes the link a context component already makes: the declaration of
// the context makes the link from the object to its parent, so that no object is identified inside one parent and
// linked to another (ADR-0086).
func (p *Plan) checkContextLinks() {
	for i, lp := range p.links {
		if lp.from == nil || lp.lt.ID.IsZero() {
			continue
		}
		for _, k := range lp.from.keys {
			if k.hasContextLink(lp.lt.ID) {
				p.errs.add(ecScaleLinkDup, ptr("links", i, "link_type"), Params{"link": lp.def.ID, "feed": lp.from.feed.ID, "link_type": lp.lt.Name},
					"link definition %s: feed %s already makes the %s link from its context component, so it is not written as a link definition", lp.def.ID, lp.from.feed.ID, lp.lt.Name)
				break
			}
		}
	}
}
