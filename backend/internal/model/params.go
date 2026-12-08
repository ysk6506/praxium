package model

import "slices"

// ResolvedParams are the parameters of one link that a query could read, after the order of the values has been
// applied (ResolveParams).
type ResolvedParams struct {
	Strength       string
	WholeNeedsPart string
	Resource       string
	// FailoverTo is the object types a failover may land on; it is the binding's list, not a single value.
	FailoverTo []string
}

// ResolveParams works out the enum parameters of a link, one value each, in this order (ADR-0059, model-links.md 2):
//
//  1. the value the link type fixes;
//  2. the value the link states itself (written), when the binding allows it; a value outside the allowed ones is
//     not taken;
//  3. the default of the binding (param_defaults);
//  4. the only value the binding allows, if it allows just one;
//  5. the default of the meaning: strength is hard and whole_needs_part is none.
//
// No link states values yet, so callers pass nil for written; the place is kept so that a later change can pass
// them without changing this order. A parameter nothing says anything about (resource of a link type that does not
// fix one) is empty.
func ResolveParams(lt LinkType, b Binding, written map[string]string) ResolvedParams {
	return ResolvedParams{
		Strength:       resolveEnum(&lt, &b, written, paramStrength),
		WholeNeedsPart: resolveEnum(&lt, &b, written, paramWhole),
		Resource:       resolveEnum(&lt, &b, written, paramResource),
		FailoverTo:     slices.Clone(b.ParamConstraints[paramFailover.Name]),
	}
}

func resolveEnum(lt *LinkType, b *Binding, written map[string]string, param ParamSpec) string {
	if v := lt.MeaningParams[param.Name]; v != "" {
		return v
	}
	allowed := allowedValues(lt, b, param)
	if v := written[param.Name]; v != "" && slices.Contains(allowed, v) {
		return v
	}
	if v := b.ParamDefaults[param.Name]; v != "" {
		return v
	}
	if len(allowed) == 1 {
		return allowed[0]
	}
	return param.Default
}

// ParamsFor gives the parameters of a link of the link type from an object of type from to one of type to, by the
// binding BindingFor picks. It is false when no binding fits.
func (r *Registry) ParamsFor(from, to ObjectTypeID, lt LinkTypeID, written map[string]string) (ResolvedParams, bool) {
	b, l, ok := r.bindingOf(from, to, lt)
	if !ok {
		return ResolvedParams{}, false
	}
	return ResolveParams(*l, *b, written), true
}

// ParamSetBy is the parameter that the attribute of a link of the link type gives the value of (the sets_param of its
// property), or false when the attribute sets none (ADR-0066, REQ-436).
func (l LinkType) ParamSetBy(attrNo int) (string, bool) {
	for i := range l.Properties {
		if p := &l.Properties[i]; p.SetsParam != "" && p.AttrNo == attrNo {
			return p.SetsParam, true
		}
	}
	return "", false
}

// WrittenParams reads the values a link states from its attributes (attribute number to text): the parameter name to
// the value, for the attributes whose property sets a parameter. It does not judge the values; ResolveParams takes
// those the binding allows (ParamAllowed says which).
func WrittenParams(lt LinkType, attrs map[int]string) map[string]string {
	var out map[string]string
	for no, v := range attrs {
		if param, ok := lt.ParamSetBy(no); ok && v != "" {
			if out == nil {
				out = map[string]string{}
			}
			out[param] = v
		}
	}
	return out
}

// ParamAllowed tells whether a link of the binding may state the value for the parameter: it is one of the values the
// order of ResolveParams takes (step 2). It is the one question the ingestion and the graph ask about a stated value
// (REQ-437), so they cannot differ from the resolution.
func ParamAllowed(lt LinkType, b Binding, param, value string) bool {
	spec, ok := SpecOf(lt.Meaning)
	if !ok {
		return false
	}
	ps, found := spec.Param(param)
	return found && ps.Kind == ParamEnum && slices.Contains(allowedValues(&lt, &b, ps), value)
}

// ParamValuesAllowed lists the values a link of the binding may state for the parameter, for the words of a problem.
func ParamValuesAllowed(lt LinkType, b Binding, param string) []string {
	if spec, ok := SpecOf(lt.Meaning); ok {
		if ps, found := spec.Param(param); found && ps.Kind == ParamEnum {
			return slices.Clone(allowedValues(&lt, &b, ps))
		}
	}
	return nil
}
