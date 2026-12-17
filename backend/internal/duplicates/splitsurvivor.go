package duplicates

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// refsOf are the references of the records an object was made of: the list the object has and the record each value came from.
func refsOf(r graph.ObjectRow) map[string]bool {
	out := map[string]bool{}
	for _, ref := range r.SourceRefs {
		out[ref] = true
	}
	for _, a := range r.Attrs {
		if a.SourceRef != "" {
			out[a.SourceRef] = true
		}
	}
	return out
}

// survivorWithout is the object that holds what the merge moved, without the values and the references that came from the records of the absorbed object: a value that came
// from one of them goes, and one the survivor had of its own before the merge and lost to it comes back. changed says the object is not as it is.
func (j SplitJob) survivorWithout(ctx context.Context, c splitSides, made map[graph.ObjectID]GroupValues) (graph.ObjectUpsert, bool, error) {
	now, found, err := j.Now.Object(ctx, c.top)
	if err != nil || !found || now.SeqTo != 0 {
		return graph.ObjectUpsert{}, false, err
	}
	if v, ok := made[c.top]; ok && v.Made {
		return graph.ObjectUpsert{Type: c.ot.ID, Existing: c.top, Name: v.Name, Attrs: v.Attrs, SourceRefs: v.SourceRefs, MinGrade: v.MinGrade}, true, nil
	}
	var own graph.ObjectRow
	hasOwn := false
	if c.top == c.s {
		if own, hasOwn, err = j.Before.Object(ctx, c.s); err != nil {
			return graph.ObjectUpsert{}, false, err
		}
	}
	live := map[string]bool{}
	for _, ref := range now.SourceRefs {
		live[ref] = true
	}
	attrs, changed := valuesWithout(now.Attrs, own.Attrs, hasOwn, c.mine, live)
	refs, refsChanged := refsWithout(now.SourceRefs, c.mine)
	if !changed && !refsChanged {
		return graph.ObjectUpsert{}, false, nil
	}
	grade := now.MinGrade
	if hasOwn {
		grade = own.MinGrade
	}
	return graph.ObjectUpsert{Type: c.ot.ID, Existing: c.top, Name: now.Name, Attrs: attrs, SourceRefs: refs, MinGrade: grade}, true, nil
}

// refsWithout are the references of a list but the given ones; changed says some went.
func refsWithout(list []string, gone map[string]bool) (out []string, changed bool) {
	out = make([]string, 0, len(list))
	for _, ref := range list {
		if gone[ref] {
			changed = true
			continue
		}
		out = append(out, ref)
	}
	return out, changed
}

// valuesWithout are the values of an object but the ones that came from the given records; a value of its own the object had (own) is put back in the place of one that went,
// when the record it came from is still one of the object (live): a record that left it since (a split of another merge) does not come back.
func valuesWithout(now, own map[int]graph.Attr, hasOwn bool, mine, live map[string]bool) (map[int]graph.Attr, bool) {
	attrs := make(map[int]graph.Attr, len(now))
	changed := false
	for no, a := range now {
		if !mine[a.SourceRef] {
			attrs[no] = a
			continue
		}
		changed = true
		if was, ok := own[no]; hasOwn && ok && !mine[was.SourceRef] && live[was.SourceRef] {
			attrs[no] = was
		}
	}
	return attrs, changed
}
