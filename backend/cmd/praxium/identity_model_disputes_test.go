package main

import "slices"

// The values that are nobody's in the reference model (ADR-0266 decision 2.4), written a second time from the rule: a step of the key priority at a time, a value that
// reaches two groups with other values of one strong scheme is nobody's, and so is, in a part that still has two such groups after the joins, every value of the step
// that reached two of its groups.
//
// The two sides of a decision of different are two things too (the supplement of decision 2.4): a weak value that both give, by a record or a group with a strong key of each
// side, is nobody's.
//
// With decisions of same (the supplement of decision 2.4) that is judged twice: by the records alone, and with the strong values of the records of one tree counted as one.
// A value is nobody's when both say so and a record outside one tree gives it.

// idmStrongOf are the strong values of a group, by scheme.
type idmStrongOf map[string]map[string]bool

func (v idmStrongOf) add(k idmKey) {
	if k.scheme != "S" && k.scheme != "U" {
		return
	}
	if v[k.scheme] == nil {
		v[k.scheme] = map[string]bool{}
	}
	v[k.scheme][k.value] = true
}

// idmSides are the sides of the decisions of different the strong keys are on, each as the number of the decision times two plus the side.
type idmSides map[string]map[int]bool

// sidesOf finds the sides from the places of the objects of the decisions (decision 4).
func (m *idmModel) sidesOf() idmSides {
	if m.asProgram || !slices.ContainsFunc(m.dec, func(d idmDecision) bool { return d.verdict == "different" }) {
		return nil
	}
	out := idmSides{}
	for i, e := range m.workOf(m.recs).excl {
		for side, keys := range e {
			for k := range keys {
				if k[0] != 'S' && k[0] != 'U' {
					continue
				}
				if out[k] == nil {
					out[k] = map[int]bool{}
				}
				out[k][i*2+side] = true
			}
		}
	}
	return out
}

// of are the sides the strong values of a group are on.
func (s idmSides) of(values idmStrongOf) map[int]bool {
	out := map[int]bool{}
	for scheme, set := range values {
		for v := range set {
			for side := range s[idmKey{scheme, v}.String()] {
				out[side] = true
			}
		}
	}
	return out
}

// opposed says that two of the groups are on the two sides of one decision.
func (s idmSides) opposed(groups map[string]bool, values map[string]idmStrongOf) bool {
	if len(s) == 0 {
		return false
	}
	for a := range groups {
		for b := range groups {
			if a != b && idmAcross(s.of(values[a]), s.of(values[b])) {
				return true
			}
		}
	}
	return false
}

func idmAcross(a, b map[int]bool) bool {
	for side := range a {
		if b[side^1] {
			return true
		}
	}
	return false
}

// crossed are the weak values that a record with a key of one side of a decision and a record with a key of the other give, also when another record makes one group of
// the two. A record with keys of both sides says nothing of either.
func (m *idmModel) crossed(sides idmSides) map[string]bool {
	given := map[string]map[int]bool{}
	for _, r := range m.recs {
		own := idmStrongOf{}
		for _, k := range r.keys {
			own.add(k)
		}
		on := sides.of(own)
		for _, k := range r.keys {
			if k.scheme != "M" {
				continue
			}
			if given[k.String()] == nil {
				given[k.String()] = map[int]bool{}
			}
			for side := range on {
				if !on[side^1] {
					given[k.String()][side] = true
				}
			}
		}
	}
	out := map[string]bool{}
	for v, on := range given {
		if idmAcross(on, on) {
			out[v] = true
		}
	}
	return out
}

func idmClash(groups map[string]bool, values map[string]idmStrongOf, one idmUF) bool {
	read := func(set map[string]bool, scheme string) map[string]bool {
		out := map[string]bool{}
		for v := range set {
			out[one.find(scheme+":"+v)] = true
		}
		return out
	}
	for a := range groups {
		for b := range groups {
			for _, scheme := range []string{"S", "U"} {
				x, y := read(values[a][scheme], scheme), read(values[b][scheme], scheme)
				if a != b && len(x) > 0 && len(y) > 0 && !idmSame(x, y) {
					return true
				}
			}
		}
	}
	return false
}

func idmSame(a, b map[string]bool) bool { return len(a) == len(b) && len(idmMinus(a, b)) == 0 }

// disputed are the keys that are nobody's.
func (m *idmModel) disputed() map[string]bool {
	alone := m.disputedWith(idmUF{})
	trees := m.treesOfRecords(alone)
	if len(trees) == 0 {
		return alone
	}
	one, first := idmUF{}, map[string]string{}
	for name, tree := range trees {
		for _, k := range m.recs[name].keys {
			if k.scheme != "S" && k.scheme != "U" {
				continue
			}
			if have, ok := first[tree+" "+k.scheme]; ok {
				one.union(have, k.String())
			} else {
				first[tree+" "+k.scheme] = k.String()
			}
		}
	}
	joined := m.disputedWith(one)
	out := map[string]bool{}
	for v := range alone {
		holders := map[string]bool{}
		for name, r := range m.recs {
			if slices.ContainsFunc(r.keys, func(k idmKey) bool { return k.String() == v }) {
				holders[trees[name]] = true
			}
		}
		// a record of no tree is of the tree "", so the value is of one tree only when every record that gives it is of that one
		if joined[v] && (len(holders) != 1 || holders[""]) {
			out[v] = true
		}
	}
	return out
}

// treesOfRecords is the tree of the decisions of same each record is of. A record gives a key an object of a tree stands at, or is in one group with such a record by the
// keys that are left when the ones given are gone; trees that a group holds are one. A record of no tree is not in it.
func (m *idmModel) treesOfRecords(gone map[string]bool) map[string]string {
	if m.asProgram || !slices.ContainsFunc(m.dec, func(d idmDecision) bool { return d.verdict == "same" }) {
		return nil
	}
	w := m.workOf(m.recs)
	tree := w.joinDecisions()
	group := idmUF{}
	for name, r := range m.recs {
		for _, k := range r.keys {
			if !gone[k.String()] {
				group.union("key "+k.String(), "record "+name)
			}
		}
	}
	one, of := idmUF{}, map[string]string{}
	for _, d := range m.dec {
		// a row that is not in force joins nothing
		if d.verdict != "same" || tree.find(d.pair[0]) != tree.find(d.pair[1]) {
			continue
		}
		for _, obj := range d.pair {
			for name, r := range m.recs {
				if !slices.ContainsFunc(r.keys, func(k idmKey) bool { return w.places[obj][k.String()] }) {
					continue
				}
				at := group.find("record " + name)
				if have, ok := of[at]; ok {
					one.union(have, tree.find(obj))
				} else {
					of[at] = tree.find(obj)
				}
			}
		}
	}
	out := map[string]string{}
	for name := range m.recs {
		if t, ok := of[group.find("record "+name)]; ok {
			out[name] = one.find(t)
		}
	}
	return out
}

// disputedWith are the keys that are nobody's when the strong values are read through one.
func (m *idmModel) disputedWith(values idmUF) map[string]bool {
	gone, up, sides := map[string]bool{}, idmUF{}, m.sidesOf()
	for step := 0; step <= 2; step++ {
		group, own := map[string]string{}, map[string]idmStrongOf{}
		holders := map[string]map[string]bool{}
		for name, r := range m.recs {
			group[name] = "record " + name
			for _, k := range r.keys {
				if idmPriority[k.scheme] < step && !gone[k.String()] {
					group[name] = up.find(k.String())
				}
			}
		}
		for name, r := range m.recs {
			g := group[name]
			if own[g] == nil {
				own[g] = idmStrongOf{}
			}
			for _, k := range r.keys {
				switch p := idmPriority[k.scheme]; {
				case p < step && !gone[k.String()]:
					own[g].add(k)
				case p == step:
					if holders[k.String()] == nil {
						holders[k.String()] = map[string]bool{}
					}
					holders[k.String()][g] = true
				}
			}
		}
		for v := range m.disputedAt(step, group, own, holders, values, sides) {
			gone[v] = true
		}
		if step == idmPriority["M"] && len(sides) > 0 {
			for v := range m.crossed(sides) {
				gone[v] = true
			}
		}
		for _, r := range m.recs {
			var live []string
			for _, k := range r.keys {
				if idmPriority[k.scheme] <= step && !gone[k.String()] {
					live = append(live, k.String())
				}
			}
			for i := 1; i < len(live); i++ {
				up.union(live[0], live[i])
			}
		}
	}
	return gone
}

func (m *idmModel) disputedAt(step int, group map[string]string, own map[string]idmStrongOf, holders map[string]map[string]bool, one idmUF, sides idmSides) map[string]bool {
	if step != idmPriority["M"] {
		// the sides of a decision of different make only weak values nobody's
		sides = nil
	}
	out := map[string]bool{}
	for v, groups := range holders {
		if idmClash(groups, own, one) || sides.opposed(groups, own) {
			out[v] = true
		}
	}
	// what is left joins the groups; full are their strong values with those of the step their own records give
	part, full := idmUF{}, map[string]idmStrongOf{}
	for g, values := range own {
		full[g] = idmStrongOf{}
		for scheme, set := range values {
			for v := range set {
				full[g].add(idmKey{scheme, v})
			}
		}
	}
	for name, r := range m.recs {
		for _, k := range r.keys {
			if idmPriority[k.scheme] == step && !out[k.String()] {
				part.union("group "+group[name], "value "+k.String())
				full[group[name]].add(k)
			}
		}
	}
	members := map[string]map[string]bool{}
	for g := range own {
		root := part.find("group " + g)
		if members[root] == nil {
			members[root] = map[string]bool{}
		}
		members[root][g] = true
	}
	var more []string
	for v, groups := range holders {
		at := members[part.find("value "+v)]
		if len(groups) > 1 && !out[v] && (idmClash(at, full, one) || sides.opposed(at, own)) {
			more = append(more, v)
		}
	}
	for _, v := range more {
		out[v] = true
	}
	return out
}

// usable are the records without the keys that are nobody's; a record that is left with none is not in it.
func (m *idmModel) usable() map[string]idmRec {
	gone, out := m.disputed(), map[string]idmRec{}
	for name, r := range m.recs {
		keys := slices.DeleteFunc(slices.Clone(r.keys), func(k idmKey) bool { return gone[k.String()] })
		if len(keys) > 0 {
			out[name] = idmRec{keys: keys, declared: r.declared}
		}
	}
	return out
}
