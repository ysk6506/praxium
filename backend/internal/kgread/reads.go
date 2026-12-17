package kgread

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// What a read touched (ADR-0201): the object types of an answer and the attributes of them the read used. The read record keeps these names (no value),
// and the consumer history is made from them. An attribute is used when its value is given back (get) or when the question names it (a condition of find).

// done is the common end of a read that was answered: the meta of the envelope, with what the server did to the question (a wait cut short), and what
// the read touched and how many results it gave, which the adapters write into the read record (ADR-0201). Every question goes through it, so a read
// that is added is in the record without its adapter having to remember it.
func done[D any](s *Service, ans query.Answer[D], capped bool, reads []access.TypeRead, count int) Result[D] {
	meta := MetaOf(ans.Meta)
	if capped {
		warns, _ := meta["warnings"].([]any)
		meta["warnings"] = append(warns, "wait_timeout_capped: the server waits at most "+durationText(s.maxWait())+" for a change number, so wait_timeout was cut to it")
	}
	return Result[D]{Data: ans.Data, Meta: meta, Reads: reads, Count: count}
}

// maxWait is the longest a question waits for a change number.
func (s *Service) maxWait() time.Duration {
	if s.MaxWait > 0 {
		return s.MaxWait
	}
	return query.MaxWaitTimeout
}

// capWait cuts the wait of a question that waits for a change number to the longest the server allows, and says whether it did.
func (s *Service) capWait(c *query.Common) bool {
	if c.MinSeq > 0 && c.WaitTimeout > s.maxWait() {
		c.WaitTimeout = s.maxWait()
		return true
	}
	return false
}

// durationText writes a wait as an ISO 8601 duration of whole seconds.
func durationText(d time.Duration) string {
	return "PT" + strconv.FormatInt(int64(d/time.Second), 10) + "S"
}

// readsOfReach: the type of the object it started from and the types of the objects it reached. The answer carries names, not values of attributes.
func readsOfReach(data query.ReachData) []access.TypeRead {
	out := []access.TypeRead{{Type: data.Object.ObjectType}}
	for _, it := range data.Items {
		if it.ObjectType != "" {
			out = append(out, access.TypeRead{Type: it.ObjectType})
		}
	}
	return out
}

// readsOfDiff: the object type the question names and the object types of the changes (a link has a type of links, which is no object type), with the attributes whose before and after values came back (a masked one did
// not). An attribute is used on the type of the change it is in.
func readsOfDiff(in query.DiffInput, data query.DiffData) []access.TypeRead {
	var out []access.TypeRead
	if in.Type != "" && in.Entity != query.DiffLink {
		out = append(out, access.TypeRead{Type: in.Type})
	}
	for _, it := range data.Items {
		if it.Type == "" || it.Entity != query.DiffObject {
			continue
		}
		r := access.TypeRead{Type: it.Type}
		for _, a := range it.Attributes {
			if !a.Masked {
				r.Attributes = append(r.Attributes, a.Name)
			}
		}
		out = append(out, r)
	}
	return out
}

// readsOfExpect: the type of the object and the attributes the check looked at. A value that is hidden from the reader was not looked at.
func readsOfExpect(data query.ExpectData) []access.TypeRead {
	r := access.TypeRead{Type: data.Object.ObjectType}
	for _, res := range data.Results {
		if res.Reason != query.ReasonMasked {
			r.Attributes = append(r.Attributes, res.Attribute)
		}
	}
	return []access.TypeRead{r}
}

// readsOfFind: the type the question names and the types the matches are of, and the attributes the conditions name, each on the types that have it.
func (s *Service) readsOfFind(in query.FindInput, data query.FindData) []access.TypeRead {
	types := []string{}
	if in.ObjectType != "" {
		types = append(types, in.ObjectType)
	}
	for _, c := range data.CountsByType {
		types = append(types, c.ObjectType)
	}
	// the counts are not in the answer unless asked for (ADR-0241): the types of the items are the types read then
	if !data.HasCounts {
		seen := map[string]bool{}
		for _, it := range data.Items {
			if !seen[it.ObjectType] {
				seen[it.ObjectType] = true
				types = append(types, it.ObjectType)
			}
		}
	}
	var names []string
	for _, f := range in.Attributes {
		names = append(names, f.Name)
	}
	// the attributes the items carry and the one a sort orders by are read too
	names = append(names, in.Fields...)
	for _, k := range in.Sort {
		names = append(names, k.Field)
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

// readsOfBatch: the types of the objects and the attributes whose values came back, on each type. A masked value did not come back.
func readsOfBatch(data query.BatchGetData) []access.TypeRead {
	var out []access.TypeRead
	for _, one := range data.Items {
		out = append(out, readsOfGet(one)...)
	}
	return out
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
	rf, p := s.ReadFilter(ctx, req)
	if p != nil {
		return none, p
	}
	data, err := s.Queries.Flapping(ctx, in, feed, rf)
	if err != nil {
		return none, s.Refuse(req, err)
	}
	return Result[query.FlappingData]{Data: data, Meta: ResolveKG(ctx, s.KGs, in.KG).Fields()}, nil
}
