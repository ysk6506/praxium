package kgread

import (
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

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
		obj := duplicateObject(id, it.Objects[i], it.Names[i])
		if full && it.Objects[i] != nil {
			obj["attributes"], obj["provenance_refs"] = attributesOrEmpty(it.Objects[i].Attributes), it.Objects[i].ProvenanceRefs
			if obj["provenance_refs"] == nil {
				obj["provenance_refs"] = []string{}
			}
		}
		objects = append(objects, obj)
	}
	out := map[string]any{"candidate_id": cd.ID, "object_type": it.TypeName, "verdict": cd.Verdict, "score": cd.Score, "state": cd.State, "decision": cd.Decision,
		"evidence": evidence, "source_ids": sources, "objects": objects, "first_seq": cd.FirstSeq, "last_seq": cd.LastSeq}
	out["apply_state"], out["problems"] = it.Apply.State, problemViews(it.Apply.Problems, full)
	if full {
		out["merge_preview"] = s.MergePreview(it)
		if len(it.KeyLines) > 0 {
			out["key_lines"] = it.KeyLines
		}
	}
	return out
}

// duplicateObject is one object of a candidate as the list shows it: who it is, and how many links it has when the caller read them. An object that is gone says so, with the
// last name it had when the caller reads it.
func duplicateObject(id string, o *query.GetData, lastName string) map[string]any {
	if o == nil {
		out := map[string]any{"object_id": id, "gone": true}
		if lastName != "" {
			out["display_name"] = lastName
		}
		return out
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

// EvidenceValues are the values the evidence of a candidate has on its two objects, as the caller reads them: a value above the caller's grade is masked. The scan keeps
// only the hash of a value, so the value is read again from the objects; a name that is not a sign of the judge of the type has no property to read.
func (s *Service) EvidenceValues(it DuplicateItem, name string) []map[string]any {
	props := s.evidenceProperties(it.Candidate.Type, name)
	out := []map[string]any{}
	for i, o := range it.Objects {
		if o == nil {
			continue
		}
		id := it.Candidate.A.String()
		if i == 1 {
			id = it.Candidate.B.String()
		}
		for _, a := range o.Attributes {
			if !slices.Contains(props, a.Name) {
				continue
			}
			v := map[string]any{"object_id": id, "attribute": a.Name}
			if a.Masked {
				v["masked"] = true
			} else {
				v["value"] = a.Value
			}
			out = append(out, v)
		}
	}
	return out
}

// evidenceProperties are the names of the properties a sign of the judge of a type reads.
func (s *Service) evidenceProperties(typeID, name string) []string {
	tid, err := kernel.ParseID[model.ObjectTypeKind](typeID)
	if err != nil {
		return nil
	}
	j, ok := s.Registry.IdentityJudgeOf(tid)
	if !ok {
		return nil
	}
	var props []string
	for _, ev := range j.Evidence {
		if ev.ID != name {
			continue
		}
		for _, key := range ev.Keys {
			for _, part := range strings.Split(key, "+") {
				if pid, err := kernel.ParseID[model.PropertyKind](part); err == nil {
					if ref, ok := s.Registry.Property(pid); ok {
						props = append(props, ref.Property.Name)
					}
				}
			}
		}
	}
	return props
}

// problemViews are the problems of the application of a decision: a kind, a place and a grade, never a value.
func problemViews(list []duplicates.ApplyProblem, lines bool) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, p := range list {
		view := map[string]any{"kind": p.Kind, "location": p.Location, "grade": p.Grade, "fix": duplicates.FixOf(p)}
		if lines && len(p.Lines) > 0 {
			view["key_lines"] = p.Lines
		}
		out = append(out, view)
	}
	return out
}
