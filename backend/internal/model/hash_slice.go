package model

import (
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Slice is the part of the model that a reader of some types and link types depends on (ADR-0235): the hash of it and the ids of the types
// and link types it holds. A change of the model that is outside the slice cannot change what the reader computes.
type Slice struct {
	Hash  kernel.Hash
	Types map[string]bool
	Links map[string]bool
}

// sliceOf is the work of one Slice call: the ids of the types as text, so that the ends of a binding (text) and the types meet.
type sliceOf struct {
	r     *Registry
	types map[string]ObjectTypeID
	in    map[string]bool
}

// Slice makes the slice of the types and the link types given. It is built the safe way round, so that it holds more than it needs and
// never less:
//
//   - a type brings its ancestors and all its subtypes, and every type that has an identity key of a scheme one of them has (objects of
//     such types are found by the same identifiers);
//   - a link type brings every type its bindings name (a trait brings the types that have it; an end of any object brings every type);
//   - every link type with a binding that names a type of the slice is in the slice, whether the reader uses it or not (what a link
//     type allows decides which links are made and which of them are kept to one).
//
// The hash is made like the hash of the whole model (computeHash): by ids, and the labels (names, descriptions, display names) are out of
// it. Every value type and every identifier scheme is in it, since a change of one of them changes what a key or a value is for any type.
// A type or a link type the model does not have makes the slice every type.
func (r *Registry) Slice(types, links []string) (Slice, error) {
	s := &sliceOf{r: r, types: make(map[string]ObjectTypeID, len(r.types)), in: map[string]bool{}}
	for id := range r.types {
		s.types[id.String()] = id
	}
	seed, whole := s.seed(types, links)
	if whole {
		for id := range s.types {
			s.in[id] = true
		}
	}
	s.addFamilies()
	out := map[string]bool{}
	for _, l := range r.defs.LinkTypes {
		if seed[l.ID.String()] || s.touches(l) {
			out[l.ID.String()] = true
		}
	}
	tree := map[string]any{
		"hash_rule":    hashRuleVersion,
		"value_types":  setOf(r.defs.ValueTypes, func(v ValueType) (string, any) { return v.ID.String(), valueTypeTree(v) }),
		"schemes":      setOf(r.defs.Schemes, schemeTree),
		"traits":       setOf(s.traits(), func(t Trait) (string, any) { return t.ID.String(), traitTree(t) }),
		"object_types": setOf(s.members(), func(t ObjectType) (string, any) { return t.ID.String(), objectTypeTree(t) }),
		"link_types": setOf(filter(r.defs.LinkTypes, func(l LinkType) bool { return out[l.ID.String()] }),
			func(l LinkType) (string, any) { return l.ID.String(), linkTypeTree(l) }),
	}
	h, err := kernel.ContentHash(tree)
	return Slice{Hash: h, Types: s.in, Links: out}, err
}

// seed puts the types given, and the types the ends of the link types given name, into the slice. It returns the link types that are in
// the model, and whether the reader is to be taken as reading every type (a type or a link type the model does not have, an end of any object).
func (s *sliceOf) seed(types, links []string) (map[string]bool, bool) {
	whole := false
	for _, id := range types {
		if _, ok := s.types[id]; ok {
			s.in[id] = true
		} else {
			whole = true
		}
	}
	linkIdx := make(map[string]int, len(s.r.links))
	for id, i := range s.r.links {
		linkIdx[id.String()] = i
	}
	seed := map[string]bool{}
	for _, id := range links {
		i, ok := linkIdx[id]
		if !ok {
			whole = true
			continue
		}
		seed[id] = true
		whole = s.addEnds(s.r.defs.LinkTypes[i]) || whole
	}
	return seed, whole
}

func filter[T any](items []T, keep func(T) bool) []T {
	var out []T
	for _, it := range items {
		if keep(it) {
			out = append(out, it)
		}
	}
	return out
}

// ends are the two ends of every binding of the link type.
func ends(l LinkType) []Endpoint {
	var out []Endpoint
	for _, b := range l.Bindings {
		out = append(out, b.From, b.To)
	}
	return out
}

// addEnds adds the types a link type names at its ends, and says whether an end is any object (or names a type there is not).
func (s *sliceOf) addEnds(l LinkType) (anyEnd bool) {
	for _, e := range ends(l) {
		switch e.Kind {
		case EndpointType:
			if _, ok := s.types[e.Ref]; ok {
				s.in[e.Ref] = true
			} else {
				anyEnd = true
			}
		case EndpointTrait:
			for id, tid := range s.types {
				if s.r.info[tid].traits[traitID(s.r, e.Ref)] {
					s.in[id] = true
				}
			}
		default:
			anyEnd = true
		}
	}
	return anyEnd
}

// traitID is the id of the trait named by the text, or the zero id (no type has it).
func traitID(r *Registry, ref string) TraitID {
	for _, t := range r.defs.Traits {
		if t.ID.String() == ref {
			return t.ID
		}
	}
	return TraitID{}
}

// touches says whether a binding of the link type names a type of the slice (or any object).
func (s *sliceOf) touches(l LinkType) bool {
	for _, e := range ends(l) {
		switch e.Kind {
		case EndpointType:
			if s.in[e.Ref] {
				return true
			}
		case EndpointTrait:
			tr := traitID(s.r, e.Ref)
			for id := range s.in {
				if s.r.info[s.types[id]].traits[tr] {
					return true
				}
			}
		default:
			return true
		}
	}
	return false
}

// addFamilies adds, until nothing is added, the ancestors and the subtypes of the types in the slice and the types that share an
// identifier scheme with one of them.
func (s *sliceOf) addFamilies() {
	users := map[IdentifierSchemeID][]string{}
	for id, tid := range s.types {
		for _, k := range s.r.info[tid].keys {
			if !k.Scheme.IsZero() {
				users[k.Scheme] = append(users[k.Scheme], id)
			}
		}
	}
	for changed := true; changed; {
		changed = false
		for id := range s.in {
			for _, other := range s.kin(id, users) {
				if !s.in[other] {
					s.in[other] = true
					changed = true
				}
			}
		}
	}
}

// kin are the types a type brings: its ancestors, its children and the types that have a key of a scheme one of its keys has.
func (s *sliceOf) kin(id string, users map[IdentifierSchemeID][]string) []string {
	tid := s.types[id]
	info := s.r.info[tid]
	var out []string
	for _, a := range info.ancestors {
		out = append(out, a.String())
	}
	for _, c := range s.r.children[tid] {
		out = append(out, c.String())
	}
	for _, k := range info.keys {
		if !k.Scheme.IsZero() {
			out = append(out, users[k.Scheme]...)
		}
	}
	return out
}

// members are the types in the slice.
func (s *sliceOf) members() []ObjectType {
	return filter(s.r.defs.ObjectTypes, func(t ObjectType) bool { return s.in[t.ID.String()] })
}

// traits are the traits the types in the slice have, their own and the ones they inherit.
func (s *sliceOf) traits() []Trait {
	have := map[TraitID]bool{}
	for id := range s.in {
		for tr := range s.r.info[s.types[id]].traits {
			have[tr] = true
		}
	}
	return filter(s.r.defs.Traits, func(t Trait) bool { return have[t.ID] })
}
