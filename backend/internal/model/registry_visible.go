package model

// What the readers show of a type (ADR-0142 decision 23). A deprecated property stays in the model: its number keeps
// the values the rows and the history have, and a get of an object still reads them. But it is no longer a property
// to ask about: the description of a type marks it, and the default columns of the screen, the filters of find and
// the views of the types of the query schema leave it out. This is the one place that says which properties those
// are; every reader takes them from here.

// IsDeprecated reports whether the property is retired by the status deprecated.
func (p Property) IsDeprecated() bool { return statusOf(p.Status) == StatusDeprecated }

// VisibleProperties returns the properties of a type that are not deprecated, in the order of EffectiveProperties.
func (r *Registry) VisibleProperties(id ObjectTypeID) []Property {
	var out []Property
	for _, p := range r.EffectiveProperties(id) {
		if !p.IsDeprecated() {
			out = append(out, p)
		}
	}
	return out
}

// DeprecatedProperties returns the deprecated properties of a type, in the order of EffectiveProperties.
func (r *Registry) DeprecatedProperties(id ObjectTypeID) []Property {
	var out []Property
	for _, p := range r.EffectiveProperties(id) {
		if p.IsDeprecated() {
			out = append(out, p)
		}
	}
	return out
}
