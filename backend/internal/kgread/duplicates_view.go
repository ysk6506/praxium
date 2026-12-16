package kgread

import "github.com/ysk6506/praxium/backend/internal/query"

// DuplicateView is the JSON of a candidate, the same for REST and for the MCP tool. The one read (full) has the objects with their attributes within the caller's grade
// and the values of the evidence read from them; the list has only who the objects are. The scan keeps a hash of a value and never the value.
func (s *Service) DuplicateView(it DuplicateItem, full bool) map[string]any {
	cd := it.Candidate
	evidence := make([]map[string]any, 0, len(cd.Evidence))
	for _, e := range cd.Evidence {
		ev := map[string]any{"name": e.Name, "value_hash": e.ValueHash}
		if full {
			ev["values"] = s.EvidenceValues(it, e.Name)
		}
		evidence = append(evidence, ev)
	}
	sources := cd.Sources
	if sources == nil {
		sources = []string{}
	}
	objects := []any{}
	for i, id := range []string{cd.A.String(), cd.B.String()} {
		obj := duplicateObject(id, it.Objects[i])
		if full && it.Objects[i] != nil {
			obj["attributes"], obj["provenance_refs"] = attributesOrEmpty(it.Objects[i].Attributes), it.Objects[i].ProvenanceRefs
			if obj["provenance_refs"] == nil {
				obj["provenance_refs"] = []string{}
			}
		}
		objects = append(objects, obj)
	}
	return map[string]any{"candidate_id": cd.ID, "object_type": it.TypeName, "verdict": cd.Verdict, "score": cd.Score, "state": cd.State, "decision": cd.Decision,
		"evidence": evidence, "source_ids": sources, "objects": objects, "first_seq": cd.FirstSeq, "last_seq": cd.LastSeq}
}

// duplicateObject is one object of a candidate as the list shows it: who it is, and how many links it has when the caller read them. An object that is gone says so.
func duplicateObject(id string, o *query.GetData) map[string]any {
	if o == nil {
		return map[string]any{"object_id": id, "gone": true}
	}
	out := map[string]any{"object_id": o.Object.ObjectID, "object_type": o.Object.ObjectType, "display_name": o.Object.DisplayName}
	if o.LinkCounts != nil {
		out["link_counts"] = map[string]any{"out": o.LinkCounts.Out, "in": o.LinkCounts.In}
	}
	return out
}

func attributesOrEmpty(list []query.AttributeValue) []query.AttributeValue {
	if list == nil {
		return []query.AttributeValue{}
	}
	return list
}
