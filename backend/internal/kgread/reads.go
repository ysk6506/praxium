package kgread

import (
	"context"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// What a read touched (ADR-0201): the object types of an answer and the attributes of them the read used. The read record keeps these names (no value),
// and the consumer history is made from them. An attribute is used when its value is given back (get) or when the question names it (a condition of find).

// readsOfFind: the type the question names and the types the matches are of, and the attributes the conditions name, each on the types that have it.
func (s *Service) readsOfFind(in query.FindInput, data query.FindData) []access.TypeRead {
	types := []string{}
	if in.ObjectType != "" {
		types = append(types, in.ObjectType)
	}
	for _, c := range data.CountsByType {
		types = append(types, c.ObjectType)
	}
	var names []string
	for _, f := range in.Attributes {
		names = append(names, f.Name)
	}
	out := make([]access.TypeRead, 0, len(types))
	for _, t := range types {
		r := access.TypeRead{Type: t}
		for _, n := range names {
			if s.typeHas(t, n) {
				r.Attributes = append(r.Attributes, n)
			}
		}
		out = append(out, r)
	}
	return out
}

// typeHas says whether the type (by name) has the attribute. An unknown type has none.
func (s *Service) typeHas(typeName, attr string) bool {
	if s.Registry == nil {
		return false
	}
	t, ok := s.Registry.ObjectTypeByName(typeName)
	if !ok {
		return false
	}
	return slices.ContainsFunc(s.Registry.EffectiveProperties(t.ID), func(p model.Property) bool { return p.Name == attr })
}

// readsOfGet: the type of the object and the attributes whose values came back. A masked value did not come back.
func readsOfGet(data query.GetData) []access.TypeRead {
	r := access.TypeRead{Type: data.Object.ObjectType}
	for _, a := range data.Attributes {
		if !a.Masked {
			r.Attributes = append(r.Attributes, a.Name)
		}
	}
	return []access.TypeRead{r}
}

// readsOfNeighbors: the type of the object and the types of its peers. The links carry no attribute value.
func readsOfNeighbors(data query.NeighborsData) []access.TypeRead {
	out := []access.TypeRead{{Type: data.Object.ObjectType}}
	for _, g := range data.Groups {
		if g.PeerType != "" {
			out = append(out, access.TypeRead{Type: g.PeerType})
		}
	}
	for _, it := range data.Items {
		if it.PeerType != "" {
			out = append(out, access.TypeRead{Type: it.PeerType})
		}
	}
	return out
}

// Flapping asks which states of the KG turn over and over (ADR-0201). It reads the light change line and the history of versions of the store, which the
// engine of the snapshots reads like the difference of two versions (ADR-0080, ADR-0198); a service without the engine is server.unavailable, as is a
// store that has no light change line.
func (s *Service) Flapping(ctx context.Context, req Request, in query.FlappingInput) (Result[query.FlappingData], *Problem) {
	var none Result[query.FlappingData]
	if p := s.ReadyHistory(); p != nil {
		return none, p
	}
	feed, ok := s.KGs.(query.LightFeed)
	if !ok {
		return none, &Problem{Code: "server.unavailable", Params: map[string]any{"reason": "no_light_change_line"}}
	}
	if in.KG == "" {
		in.KG = req.KG
	}
	data, err := s.Queries.Flapping(ctx, in, feed)
	if err != nil {
		return none, s.Refuse(req, err)
	}
	return Result[query.FlappingData]{Data: data, Meta: map[string]any{"kg": in.KG}}, nil
}
