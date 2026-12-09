package model

import (
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func (c *checker) checkLinkTypes() {
	var claims []nameClaim
	bindingIDs := map[BindingID]bool{}
	for i := range c.defs.LinkTypes {
		l := &c.defs.LinkTypes[i]
		what := describe("link type", l.ID)
		c.requireName(what, FormUpperSnake, l.Name)
		c.checkAliases(what, FormUpperSnake, l.Aliases)
		if !l.Namespace.Valid() {
			c.fail(CodeClosedList, "%s has namespace %q: want std, org, ext or sys", what, l.Namespace)
		}
		if l.DelayClass != "" && l.DelayClass != DelayImmediate && l.DelayClass != DelayDelayed {
			c.fail(CodeClosedList, "%s has delay_class %q: want immediate or delayed", what, l.DelayClass)
		}
		c.checkLinkMeaning(what, l)
		c.checkLinkProperties(what, l)
		c.checkBindings(what, l, bindingIDs)
		c.checkLife(what, l.Status, l.SupersededBy.String(), l.ID.String(), lookupIn(c.links))
		claims = append(claims, claimsOf(what, l.Namespace, l.Name, l.Aliases)...)
	}
	c.checkClaims("link type name", claims)
}

// checkLinkMeaning checks the meaning and the parameters a link type fixes.
// Only enum parameters are fixed at the link type; supplied_by always fixes its resource.
func (c *checker) checkLinkMeaning(what string, l *LinkType) {
	spec, ok := SpecOf(l.Meaning)
	if !ok {
		c.fail(CodeClosedList, "%s has the meaning %q: want one of the eleven meanings", what, l.Meaning)
		return
	}
	names := make([]string, 0, len(l.MeaningParams))
	for name := range l.MeaningParams {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		param, found := spec.Param(name)
		switch {
		case !found || param.Kind != ParamEnum:
			c.fail(CodeLinkMeaning, "%s: the meaning %s has no enum parameter %q to fix", what, l.Meaning, name)
		case !oneOf(l.MeaningParams[name], param.Values):
			c.fail(CodeLinkMeaning, "%s fixes %s to %q: want one of %v", what, name, l.MeaningParams[name], param.Values)
		}
	}
	if spec.FromParam != "" && l.MeaningParams[spec.FromParam] == "" {
		c.fail(CodeLinkMeaning, "%s: the meaning %s must fix %s", what, l.Meaning, spec.FromParam)
	}
}

// checkLinkProperties checks the properties of a link. A link is never volatile:
// even a link that moves often is an ordinary change (ADR-0007 2).
func (c *checker) checkLinkProperties(what string, l *LinkType) {
	var own []*Property
	setBy := map[string]PropertyID{}
	for j := range l.Properties {
		p := &l.Properties[j]
		c.checkProperty(p, what)
		c.checkSetsParam(what, l, p, setBy)
		if p.EffectiveHistory() == HistoryVolatile {
			c.fail(CodeLinkVolatile, "%s has the property %s, which is volatile: links are always versioned", what, p.ID)
		}
		own = append(own, p)
	}
	c.checkPropertyNames(what, own)
}

// checkSetsParam checks the sets_param of a property of a link type (ADR-0066, REQ-436): it names an enum parameter of
// the meaning that the link type does not fix, the property lists exactly the values of the parameter, is not required
// and is open, and no other property of the link type sets the same parameter. Organization properties may not set one yet.
func (c *checker) checkSetsParam(what string, l *LinkType, p *Property, setBy map[string]PropertyID) {
	if p.SetsParam == "" {
		return
	}
	pwhat := "property " + p.ID.String() + " of " + what
	param, found := ParamSpec{}, false
	if spec, ok := SpecOf(l.Meaning); ok {
		param, found = spec.Param(p.SetsParam)
	}
	switch {
	case p.Namespace != "":
		c.fail(CodeLinkMeaning, "%s sets the parameter %q: only a standard property may set a parameter for now", pwhat, p.SetsParam)
	case !found || param.Kind != ParamEnum:
		c.fail(CodeLinkMeaning, "%s sets %q, which is no enum parameter of the meaning %s", pwhat, p.SetsParam, l.Meaning)
	case l.MeaningParams[param.Name] != "":
		c.fail(CodeLinkMeaning, "%s sets %q, which the link type fixes", pwhat, p.SetsParam)
	case !sameValues(p.EnumValues, param.Values):
		c.fail(CodeLinkMeaning, "%s sets %q: its enum values must be exactly %v", pwhat, p.SetsParam, param.Values)
	}
	if p.Required {
		c.fail(CodeLinkMeaning, "%s sets %q and cannot be required: a link may leave the value out", pwhat, p.SetsParam)
	}
	if p.EffectiveSensitivity() != SensitivityOpen {
		c.fail(CodeLinkMeaning, "%s sets %q and must be open, not %s", pwhat, p.SetsParam, p.EffectiveSensitivity())
	}
	if first, dup := setBy[p.SetsParam]; dup {
		c.fail(CodeLinkMeaning, "%s sets %q, which %s sets already", pwhat, p.SetsParam, first)
	}
	setBy[p.SetsParam] = p.ID
}

// noSetsParam refuses sets_param on a property that is not one of a link type.
func (c *checker) noSetsParam(what string, p *Property) {
	if p.SetsParam != "" {
		c.fail(CodeLinkMeaning, "property %s of %s sets the parameter %q: only a property of a link type may", p.ID, what, p.SetsParam)
	}
}

func sameValues(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

type bindingKey struct{ from, to Endpoint }

func (c *checker) checkBindings(what string, l *LinkType, bindingIDs map[BindingID]bool) {
	seen := map[bindingKey]bool{}
	for j := range l.Bindings {
		b := &l.Bindings[j]
		bwhat := describe("binding", b.ID) + " of " + what
		switch {
		case b.ID.IsZero():
			c.fail(CodeRequiredField, "a binding of %s has no id", what)
		case bindingIDs[b.ID]:
			c.fail(CodeDuplicateID, "binding id %s is used twice", b.ID)
		}
		bindingIDs[b.ID] = true
		if !oneOf(b.Cardinality, []Cardinality{CardOneToOne, CardOneToMany, CardManyToOne, CardManyToMany}) {
			c.fail(CodeClosedList, "%s has cardinality %q: want 1:1, 1:N, N:1 or N:M", bwhat, b.Cardinality)
		}
		c.checkEndpoint(bwhat, b.From, CodeBindingEndpoint)
		c.checkEndpoint(bwhat, b.To, CodeBindingEndpoint)
		if seen[bindingKey{b.From, b.To}] {
			c.fail(CodeBindingDuplicate, "%s joins the same ends as an earlier binding", bwhat)
		}
		seen[bindingKey{b.From, b.To}] = true
		c.checkConstraints(bwhat, l, b)
		c.checkDefaults(bwhat, l, b)
		c.checkPointToPoint(bwhat, l, b)
	}
}

// checkPointToPoint lets only a binding of a connected_to link type that joins a network port to a network port turn the
// point-to-point meaning on: an end that is a type of the network layer that is an Interface or one of its subtypes. The
// neighbour relation of two devices and a power connection are not point-to-point (ADR-0059 decision 5, REQ-424).
func (c *checker) checkPointToPoint(what string, l *LinkType, b *Binding) {
	if !b.PointToPoint {
		return
	}
	if l.Meaning != MeaningConnectedTo || !c.isNetworkPort(b.From) || !c.isNetworkPort(b.To) {
		c.fail(CodeBindingPointToPoint, "%s turns on point-to-point, which only a binding of a connected_to link type from a network port to a network port may", what)
	}
}

// networkPortType is the type whose subtypes, with itself, are the network ports.
const networkPortType = "ot.interface"

// isNetworkPort says whether an end names an Interface or a subtype of it that is in the network layer.
func (c *checker) isNetworkPort(e Endpoint) bool {
	if e.Kind != EndpointType {
		return false
	}
	ref, err := kernel.ParseID[ObjectTypeKind](e.Ref)
	if err != nil {
		return false
	}
	t := c.types[ref]
	if t == nil || t.Layer != LayerNetwork {
		return false
	}
	for hops := 0; t != nil && hops < 64; hops++ {
		if t.ID.String() == networkPortType {
			return true
		}
		t = c.types[t.Parent]
	}
	return false
}

// checkEndpoint checks that the type or trait an end names exists. The code is
// the one the caller wants: a binding end and an action target fail differently.
func (c *checker) checkEndpoint(what string, e Endpoint, code kernel.Code) {
	switch e.Kind {
	case EndpointAny:
		if e.Ref != "" {
			c.fail(code, "%s: an end for any object names nothing, not %q", what, e.Ref)
		}
	case EndpointType:
		if !lookupIn(c.types)(e.Ref) {
			c.fail(code, "%s: the end names the object type %q, which does not exist", what, e.Ref)
		}
	case EndpointTrait:
		if !lookupIn(c.traits)(e.Ref) {
			c.fail(code, "%s: the end names the trait %q, which does not exist", what, e.Ref)
		}
	default:
		c.fail(CodeClosedList, "%s: an end is a type, a trait or any, not %q", what, e.Kind)
	}
}

// checkConstraints checks the parameter constraints of a binding: they name
// enum or type-reference parameters of the meaning and narrow what the link
// type allows, never widen it.
func (c *checker) checkConstraints(what string, l *LinkType, b *Binding) {
	spec, ok := SpecOf(l.Meaning)
	if !ok {
		return
	}
	names := make([]string, 0, len(b.ParamConstraints))
	for name := range b.ParamConstraints {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		values := b.ParamConstraints[name]
		param, found := spec.Param(name)
		if !found || !param.narrowable() || len(values) == 0 {
			c.fail(CodeBindingConstraint, "%s constrains %q, which is not a parameter of %s that a binding can narrow (or lists no value)", what, name, l.Meaning)
			continue
		}
		c.checkConstraintValues(what, l, param, values)
	}
}

func (c *checker) checkConstraintValues(what string, l *LinkType, param ParamSpec, values []string) {
	fixed := l.MeaningParams[param.Name]
	for _, value := range values {
		switch {
		case param.Kind == ParamTypeRef && !lookupIn(c.types)(value):
			c.fail(CodeBindingConstraint, "%s: %s names the object type %q, which does not exist", what, param.Name, value)
		case param.Kind == ParamEnum && !oneOf(value, param.Values):
			c.fail(CodeBindingConstraint, "%s: %s allows %q, which is not one of %v", what, param.Name, value, param.Values)
		case fixed != "" && value != fixed:
			c.fail(CodeBindingConstraint, "%s: %s allows %q but the link type fixes it to %q", what, param.Name, value, fixed)
		}
	}
}

// allowedValues is what a link of the binding may say for an enum parameter: the link type's value if it fixes one,
// else the values the binding narrows to, else every value of the parameter.
func allowedValues(l *LinkType, b *Binding, param ParamSpec) []string {
	if fixed := l.MeaningParams[param.Name]; fixed != "" {
		return []string{fixed}
	}
	if values := b.ParamConstraints[param.Name]; len(values) > 0 {
		return values
	}
	return param.Values
}

// checkDefaults checks the parameter defaults of a binding. A default names an enum parameter of the meaning and
// is one of the values the binding allows. A binding that allows several values, none of which is the default of
// the meaning, must say which one a link takes: the meaning cannot be guessed for it.
func (c *checker) checkDefaults(what string, l *LinkType, b *Binding) {
	spec, ok := SpecOf(l.Meaning)
	if !ok {
		return
	}
	names := make([]string, 0, len(b.ParamDefaults))
	for name := range b.ParamDefaults {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		param, found := spec.Param(name)
		switch {
		case !found || param.Kind != ParamEnum:
			c.fail(CodeBindingConstraint, "%s gives a default for %q, which is not an enum parameter of %s", what, name, l.Meaning)
		case !oneOf(b.ParamDefaults[name], allowedValues(l, b, param)):
			c.fail(CodeBindingConstraint, "%s: the default of %s is %q, which is not one of the values it allows: %v", what, name, b.ParamDefaults[name], allowedValues(l, b, param))
		}
	}
	for _, param := range spec.Params {
		allowed := allowedValues(l, b, param)
		if param.Default == "" || len(allowed) < 2 || oneOf(param.Default, allowed) || b.ParamDefaults[param.Name] != "" {
			continue
		}
		c.fail(CodeBindingConstraint, "%s allows %v for %s, which leaves out %q, the default of the meaning: it needs param_defaults for %s", what, allowed, param.Name, param.Default, param.Name)
	}
}

func (c *checker) checkActionTypes() {
	var claims []nameClaim
	for i := range c.defs.ActionTypes {
		a := &c.defs.ActionTypes[i]
		what := describe("action type", a.ID)
		c.requireName(what, FormSnake, a.Name)
		c.checkAliases(what, FormSnake, a.Aliases)
		if !a.Namespace.Valid() {
			c.fail(CodeClosedList, "%s has namespace %q: want std, org, ext or sys", what, a.Namespace)
		}
		if len(a.AppliesTo) == 0 {
			c.fail(CodeRequiredField, "%s names no type or trait it applies to", what)
		}
		for _, target := range a.AppliesTo {
			c.checkEndpoint(what, target, CodeActionRef)
		}
		c.checkRisk(what, a)
		c.checkLife(what, a.Status, a.SupersededBy.String(), a.ID.String(), lookupIn(c.actions))
		claims = append(claims, claimsOf(what, a.Namespace, a.Name, a.Aliases)...)
	}
	c.checkClaims("action type name", claims)
}

// checkRisk checks the four risk axes against each other: an action that
// mutates says whether it can be undone, one that does not has no
// reversibility, and an action with an inverse is reversible.
func (c *checker) checkRisk(what string, a *ActionType) {
	if !oneOf(a.Disruption, []Disruption{DisruptionNone, DisruptionServiceAffecting, DisruptionDataLoss}) {
		c.fail(CodeClosedList, "%s has disruption %q: want none, service_affecting or data_loss", what, a.Disruption)
	}
	switch {
	case a.Mutates && a.Reversibility != Reversible && a.Reversibility != Irreversible:
		c.fail(CodeActionRisk, "%s mutates and must say reversible or irreversible, not %q", what, a.Reversibility)
	case !a.Mutates && a.Reversibility != "":
		c.fail(CodeActionRisk, "%s does not mutate, so it has no reversibility", what)
	}
	if a.Inverse.IsZero() {
		return
	}
	if c.actions[a.Inverse] == nil || a.Inverse == a.ID {
		c.fail(CodeActionRef, "%s names the inverse %s, which is itself or does not exist", what, a.Inverse)
	}
	if a.Reversibility != Reversible {
		c.fail(CodeActionRisk, "%s has an inverse and must be reversible", what)
	}
}
