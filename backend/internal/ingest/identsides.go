package ingest

// What the decisions of different say to the judging of the disputed values (ADR-0266 decision 2.4). The two sides of a decision are two things, as two groups with
// other values of a strong key are: a weak value that both sides give is nobody's. A strong value is not judged so (a key of each side in one record is taken apart by the
// joins of the keys, identsplit.go).

// keySides are the sides of the decisions of different the keys are on, each side as the number of the decision times two plus the side.
type keySides map[KeyHash][]int

// sideSet are the sides some keys are on.
type sideSet map[int]bool

// add adds the sides the strong keys among keys are on.
func (s keySides) add(to sideSet, values strongValues) sideSet {
	for _, set := range values {
		for sig := range set {
			for _, side := range s[sig] {
				if to == nil {
					to = sideSet{}
				}
				to[side] = true
			}
		}
	}
	return to
}

// across says that one of the sides of a and the other side of the same decision is one of b.
func across(a, b sideSet) bool {
	for side := range a {
		if b[side^1] {
			return true
		}
	}
	return false
}

// opposed says that two of the groups have strong keys of the two sides of one decision.
func (s keySides) opposed(groups []stepGroup, values map[stepGroup]strongValues) bool {
	if len(s) == 0 {
		return false
	}
	var seen sideSet
	for _, g := range groups {
		on := s.add(nil, values[g])
		// the groups of the list are different ones, so that the sides of this one are compared with the sides of the others only
		if across(on, seen) {
			return true
		}
		for side := range on {
			if seen == nil {
				seen = sideSet{}
			}
			seen[side] = true
		}
	}
	return false
}

// crossed are the weak values that a record with a strong key of one side of a decision and a record with a strong key of the other give, also when a third record makes
// one group of the two. A record with keys of both sides of a decision says nothing of either side of it.
func (s keySides) crossed(records []GroupRecord) map[KeyHash]GroupKey {
	if len(s) == 0 {
		return nil
	}
	given, out := map[KeyHash]sideSet{}, map[KeyHash]GroupKey{}
	for _, r := range records {
		own := strongValues{}
		for _, k := range r.Keys {
			own.add(k)
		}
		on := s.add(nil, own)
		one := sideSet{}
		for side := range on {
			if !on[side^1] {
				one[side] = true
			}
		}
		if len(one) == 0 {
			continue
		}
		for _, k := range r.Keys {
			if k.Strong {
				continue
			}
			if across(one, given[k.Sig]) {
				out[k.Sig] = k
			}
			if given[k.Sig] == nil {
				given[k.Sig] = sideSet{}
			}
			for side := range one {
				given[k.Sig][side] = true
			}
		}
	}
	return out
}

// sidesOfRows are the sides the keys of the records are on by the decisions of different among the rows, found from where the objects of the decisions stand.
func sidesOfRows(records []GroupRecord, rows []GroupDecision) keySides {
	different := false
	for _, d := range rows {
		different = different || !d.Same
	}
	if !different {
		return nil
	}
	w := newGroupWork(records, rows)
	w.place()
	out := keySides{}
	for i, sides := range w.sides {
		for side, keys := range sides.keys {
			for _, sig := range keys {
				out[sig] = append(out[sig], i*2+side)
			}
		}
	}
	return out
}
