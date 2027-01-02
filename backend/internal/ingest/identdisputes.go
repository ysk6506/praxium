package ingest

import (
	"cmp"
	"maps"
	"slices"
)

// The values that are nobody's (ADR-0266 decision 2.4). The two sides of a decision of different are two things too (identsides.go). The keys are taken a step of their priority at a time, over the groups the steps before made. A value of the
// step that reaches two groups with other values of one strong method is disputed: no record has it, and every record of the groups it reaches is told. What is left
// joins; a part that still has two such groups (they were joined through groups without that strong key) loses every value of the step that reached two of its groups.
// The answer depends on the set of the records, their keys and the trees of the decisions of same alone, not on an order of records or signatures.
//
// A decision of same says that what its tree holds is one thing (identsame.go). The values are first judged by the records alone. A value that is disputed so stays
// disputed only when it still is with the strong values of one tree counted as one, and when a record outside that tree gives it. So a decision takes disputes away and
// makes none: nothing the records hold together is split by it.

// disputes is the outcome: the keys that are nobody's and the records (by their ids) that are told of it.
type disputes struct {
	keys map[KeyHash]bool
	told map[string]bool
}

// stepGroup is a group as a step finds it: the root of the keys of the earlier steps, or a record on its own that has none.
type stepGroup struct {
	root KeyHash
	rec  int
}

// strongValues are the strong keys of a group, by their method.
type strongValues map[string]map[KeyHash]bool

func (v strongValues) add(k GroupKey) {
	if !k.Strong {
		return
	}
	if v[k.Method] == nil {
		v[k.Method] = map[KeyHash]bool{}
	}
	v[k.Method][k.Sig] = true
}

// clash says that two of the groups have other values of one strong method, the values one gives being read through same.
func clash(groups []stepGroup, values map[stepGroup]strongValues, same oneValues) bool {
	first := map[string]map[KeyHash]bool{}
	for _, g := range groups {
		for method, given := range values[g] {
			set := same.of(given)
			have, ok := first[method]
			if !ok {
				first[method] = set
				continue
			}
			if !maps.Equal(have, set) {
				return true
			}
		}
	}
	return false
}

// disputeStep is one step: the groups as they stand before it, the values of the step and the groups each reaches.
type disputeStep struct {
	up      *groupSets
	group   []stepGroup
	values  []([]KeyHash)
	holders map[KeyHash][]stepGroup
	own     map[stepGroup]strongValues
	// same makes one value of the strong values of one tree of the decisions of same, and sides are the sides of the decisions of different the keys are on
	same  oneValues
	sides keySides
	// weak says which values of the step are of a weak key
	weak map[KeyHash]bool
}

func newDisputeStep(up *groupSets, records []GroupRecord, stage int, gone map[KeyHash]bool, same oneValues, sides keySides) *disputeStep {
	s := &disputeStep{up: up, same: same, sides: sides, group: make([]stepGroup, len(records)), values: make([][]KeyHash, len(records)),
		holders: map[KeyHash][]stepGroup{}, own: map[stepGroup]strongValues{}, weak: map[KeyHash]bool{}}
	held := map[stepNode]bool{}
	for i, r := range records {
		s.enter(i, r, stage, gone)
		for _, k := range r.Keys {
			if k.Stage != stage {
				continue
			}
			s.values[i] = append(s.values[i], k.Sig)
			if !k.Strong {
				s.weak[k.Sig] = true
			}
			if at := (stepNode{group: s.group[i], value: k.Sig}); !held[at] {
				held[at] = true
				s.holders[k.Sig] = append(s.holders[k.Sig], s.group[i])
			}
		}
	}
	return s
}

// enter finds the group the record is of before the step and adds the strong keys it gives of the earlier steps to the group's.
func (s *disputeStep) enter(i int, r GroupRecord, stage int, gone map[KeyHash]bool) {
	s.group[i] = stepGroup{rec: i + 1}
	var earlier []GroupKey
	for _, k := range r.Keys {
		if k.Stage < stage && !gone[k.Sig] {
			earlier = append(earlier, k)
		}
	}
	if len(earlier) > 0 {
		s.group[i] = stepGroup{root: s.up.find(earlier[0].Sig)}
	}
	if s.own[s.group[i]] == nil {
		s.own[s.group[i]] = strongValues{}
	}
	for _, k := range earlier {
		s.own[s.group[i]].add(k)
	}
}

// stepNode is a group, a value of the step, or the two.
type stepNode struct {
	group   stepGroup
	value   KeyHash
	isValue bool
}

// full are the strong keys each group has with the values of the step its own records give it, the disputed ones left out.
func (s *disputeStep) full(records []GroupRecord, stage int, first map[KeyHash]bool) map[stepGroup]strongValues {
	out := map[stepGroup]strongValues{}
	for g, v := range s.own {
		out[g] = strongValues{}
		for method, set := range v {
			out[g][method] = map[KeyHash]bool{}
			for sig := range set {
				out[g][method][sig] = true
			}
		}
	}
	for i, r := range records {
		for _, k := range r.Keys {
			if k.Stage == stage && !first[k.Sig] {
				out[s.group[i]].add(k)
			}
		}
	}
	return out
}

// disputed are the values of the step that are nobody's.
func (s *disputeStep) disputed(records []GroupRecord, stage int) map[KeyHash]bool {
	out := map[KeyHash]bool{}
	for v, groups := range s.holders {
		if len(groups) > 1 && (clash(groups, s.own, s.same) || s.weak[v] && s.sides.opposed(groups, s.own)) {
			out[v] = true
		}
	}
	s.partsThatStillClash(records, stage, out)
	return out
}

// partsThatStillClash joins what is left and adds to out the values that join two groups of a part that still has two groups with other values.
func (s *disputeStep) partsThatStillClash(records []GroupRecord, stage int, out map[KeyHash]bool) {
	part := partSets{}
	for i, values := range s.values {
		for _, v := range values {
			if !out[v] {
				part.union(stepNode{group: s.group[i]}, stepNode{value: v, isValue: true})
			}
		}
	}
	members := map[stepNode][]stepGroup{}
	for g := range s.own {
		root := part.find(stepNode{group: g})
		members[root] = append(members[root], g)
	}
	faults := s.faults(members, s.full(records, stage, out))
	for v, groups := range s.holders {
		at := faults[part.find(stepNode{value: v, isValue: true})]
		if len(groups) > 1 && !out[v] && (at.strong || s.weak[v] && at.sided) {
			out[v] = true
		}
	}
}

// partFault is what is wrong with a part: two groups with other values of a strong key, or two groups on the two sides of a decision of different.
type partFault struct{ strong, sided bool }

// faults are what is wrong with each part, by the strong keys its groups have with the values of the step (full) and without them (own).
func (s *disputeStep) faults(members map[stepNode][]stepGroup, full map[stepGroup]strongValues) map[stepNode]partFault {
	out := map[stepNode]partFault{}
	for root, groups := range members {
		if len(groups) > 1 {
			out[root] = partFault{strong: clash(groups, full, s.same), sided: s.sides.opposed(groups, s.own)}
		}
	}
	return out
}

// partSets is a union-find over the groups and values of a step.
type partSets map[stepNode]stepNode

func (s partSets) find(x stepNode) stepNode {
	for {
		p, ok := s[x]
		if !ok {
			return x
		}
		if q, ok := s[p]; ok {
			s[x] = q
		}
		x = p
	}
}

func (s partSets) union(a, b stepNode) {
	if a, b = s.find(a), s.find(b); a != b {
		s[a] = b
	}
}

// findDisputes are the values that are nobody's among the records, with the decisions of same the records say they are in (GroupRecord.Trees) and the sides of the
// decisions of different their keys are on.
func findDisputes(records []GroupRecord, sides keySides) disputes {
	alone := disputeSteps(records, sides, nil, nil)
	trees := treesOfRecords(records, alone.keys)
	if trees == nil || len(alone.keys) == 0 {
		return alone
	}
	joined := disputeSteps(records, sides, trees.values(records), nil)
	kept := map[KeyHash]bool{}
	for v := range alone.keys {
		if joined.keys[v] && !trees.holdsAlone(records, v) {
			kept[v] = true
		}
	}
	// the groups are those of the records alone; only the values that stay disputed are told of
	return disputes{keys: kept, told: disputeSteps(records, sides, nil, kept).told}
}

// disputeSteps runs the steps over the records. The records that a value of tellOf reaches are told, or of every disputed value when tellOf is nil.
func disputeSteps(records []GroupRecord, sides keySides, same oneValues, tellOf map[KeyHash]bool) disputes {
	out := disputes{keys: map[KeyHash]bool{}, told: map[string]bool{}}
	keys := map[KeyHash]GroupKey{}
	var stages []int
	for _, r := range records {
		for _, k := range r.Keys {
			keys[k.Sig] = k
			stages = append(stages, k.Stage)
		}
	}
	slices.SortFunc(stages, cmp.Compare[int])
	up, crossed := newGroupSets(keys), sides.crossed(records)
	for _, stage := range slices.Compact(stages) {
		s := newDisputeStep(up, records, stage, out.keys, same, sides)
		found := s.disputed(records, stage)
		for v, k := range crossed {
			if k.Stage == stage {
				found[v] = true
			}
		}
		out.tell(records, s, found, tellOf)
		for v := range found {
			out.keys[v] = true
		}
		for _, r := range records {
			var first *KeyHash
			for _, k := range r.Keys {
				if k.Stage > stage || out.keys[k.Sig] {
					continue
				}
				if first == nil {
					first = &k.Sig
					continue
				}
				up.union(*first, k.Sig)
			}
		}
	}
	return out
}

// tell marks the records of every group a disputed value of the step reaches, of the values of tellOf only when it is given.
func (d disputes) tell(records []GroupRecord, s *disputeStep, found, tellOf map[KeyHash]bool) {
	reached := map[stepGroup]bool{}
	for v := range found {
		if tellOf != nil && !tellOf[v] {
			continue
		}
		for _, g := range s.holders[v] {
			reached[g] = true
		}
	}
	for i, r := range records {
		if reached[s.group[i]] {
			d.told[r.ID] = true
		}
	}
}

// strip takes the disputed keys from the records: the records that keep a key, the ones that are left with none and a refusal for each key taken.
func (d disputes) strip(records []GroupRecord) (kept, bare []GroupRecord, refused []GroupRefusal) {
	for _, r := range records {
		var keys []GroupKey
		for _, k := range r.Keys {
			if d.keys[k.Sig] {
				refused = append(refused, GroupRefusal{Record: r.ID, Key: k.Sig})
				continue
			}
			keys = append(keys, k)
		}
		if len(keys) == 0 && len(r.Keys) > 0 {
			bare = append(bare, r)
		}
		r.Keys = keys
		kept = append(kept, r)
	}
	return kept, bare, refused
}

// bareMemory is what is kept of a record every key of which is disputed: it is under no object, and what it was under before a merge stays while it gives the keys.
func bareMemory(r GroupRecord) GroupMemory {
	if !r.Kept {
		return GroupMemory{}
	}
	return GroupMemory{Before: r.Before}
}
