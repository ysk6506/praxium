package duplicates

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The strong keys of an object are what a decision keeps of it (ADR-0242 decision 3): a KG that is built again finds the pair by them without the ids of the objects.

// StrongKeysOf are the strong keys the objects have in the snapshot, each as the key it is (the identifier scheme or the properties it is made of) and the value, in order.
// An object that is not there, or of a type that has no judge, gives none.
func StrongKeysOf(ctx context.Context, reg *model.Registry, snap graph.Snapshot, typeID model.ObjectTypeID, ids ...graph.ObjectID) ([]ExceptionKey, error) {
	j, ok := reg.IdentityJudgeOf(typeID)
	if !ok {
		return nil, nil
	}
	facts := NewFacts(reg, snap)
	var out []ExceptionKey
	for _, id := range ids {
		row, found, err := snap.Object(ctx, id)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		keys, err := strongOf(ctx, facts, j, row)
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			out = append(out, ExceptionKey{Object: id.String(), Scheme: k.Scheme, Value: k.Value})
		}
	}
	return out, nil
}

func strongOf(ctx context.Context, facts *Facts, j model.IdentityJudge, row graph.ObjectRow) ([]ExceptionKey, error) {
	f, err := facts.Of(ctx, j, row)
	if err != nil {
		return nil, err
	}
	var names []string
	for k := range f.Keys {
		if j.Strong[k] {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	var out []ExceptionKey
	for _, n := range names {
		for _, v := range f.Keys[n] {
			out = append(out, ExceptionKey{Scheme: n, Value: v})
		}
	}
	return out, nil
}

// SharedStrongKeys are the strong keys two objects have a value of in common, by name. A pair that was decided to be two things and has one now is contradicted by what the
// KG learned since.
func SharedStrongKeys(ctx context.Context, reg *model.Registry, snap graph.Snapshot, typeID model.ObjectTypeID, a, b graph.ObjectID) ([]string, error) {
	keys, err := StrongKeysOf(ctx, reg, snap, typeID, a, b)
	if err != nil {
		return nil, err
	}
	seen := map[string]map[string]bool{}
	var shared []string
	for _, k := range keys {
		id := k.Scheme + "\x00" + k.Value
		if seen[id] == nil {
			seen[id] = map[string]bool{}
		}
		seen[id][k.Object] = true
		if len(seen[id]) == 2 && !slices.Contains(shared, k.Scheme) {
			shared = append(shared, k.Scheme)
		}
	}
	sort.Strings(shared)
	return shared, nil
}

// DecisionRow makes the row of a decision a person made of a candidate: the pair in order, what was decided, the reason, the candidate it was made on and the keys of the two.
func DecisionRow(c Candidate, verdict, survivor, reason string, keys []ExceptionKey) (ExceptionRow, error) {
	if verdict != VerdictSame && verdict != VerdictDifferent {
		return ExceptionRow{}, fmt.Errorf("the verdict is same or different, not %q", verdict)
	}
	a, b := Pair(c.A, c.B)
	row := ExceptionRow{Pair: []string{a.String(), b.String()}, Verdict: verdict, Reason: reason, EvidenceRef: c.ID, Keys: keys}
	if verdict == VerdictSame {
		row.Survivor = survivor
	}
	return row, nil
}

// KeepKeys are the keys a row keeps when a decision replaces it: the keys the new decision read of an object, and for an object it read none of (the absorbed object of a merge
// has none left to read) the keys the row had.
func KeepKeys(fresh, held []ExceptionKey, pair []string) []ExceptionKey {
	have := map[string]bool{}
	for _, k := range fresh {
		have[k.Object] = true
	}
	out := slices.Clone(fresh)
	for _, k := range held {
		if !have[k.Object] && slices.Contains(pair, k.Object) {
			out = append(out, k)
		}
	}
	return out
}

// RevertKeys are the keys of the row that undoes a merge (the row of the verdict same becomes one of different): each object has the keys it had when the merge was decided,
// and the objects now (fresh) add what they gained since. A key the survivor holds now that only the absorbed object held when the merge was decided came from the absorbed
// object by the merge (the survivor took its values), so it is the absorbed object's alone: two keys that are the same keep nothing apart (ADR-0255 decision 2).
func RevertKeys(fresh, held []ExceptionKey, pair []string) []ExceptionKey {
	id := func(k ExceptionKey) string { return k.Scheme + "\x00" + k.Value }
	heldOf := map[string]map[string]bool{}
	for _, k := range held {
		if heldOf[k.Object] == nil {
			heldOf[k.Object] = map[string]bool{}
		}
		heldOf[k.Object][id(k)] = true
	}
	other := func(object string) string {
		if len(pair) == 2 && pair[0] == object {
			return pair[1]
		}
		return pair[0]
	}
	seen := map[string]bool{}
	var out []ExceptionKey
	for _, list := range [][]ExceptionKey{fresh, held} {
		for _, k := range list {
			key := k.Object + "\x00" + id(k)
			if seen[key] || !slices.Contains(pair, k.Object) {
				continue
			}
			seen[key] = true
			if heldOf[other(k.Object)][id(k)] && !heldOf[k.Object][id(k)] {
				continue // the key came from the other object
			}
			out = append(out, k)
		}
	}
	return out
}
