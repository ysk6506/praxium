package main

import (
	"flag"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The properties of the rules of ADR-0266 on the reference model alone, over random orders of records and decisions (the ADR's "순수 함수의 무작위 시험"): a second
// computing changes nothing, no two bundles share an id, the two sides of a decision of different are never one bundle, a decision of same splits no records while there is no
// decision of different, and withdrawing a decision of same gives the ids back under the conditions of decision 3. To run more: -idm.orders=20000.
var idmOrders = flag.Int("idm.orders", 2000, "how many random orders each property of the reference model is checked on")

type idmRandom struct {
	m   *idmModel
	rng *kernel.SeededRng
	nv  int
	log []string
}

func (r *idmRandom) pick(n int) int { return int(r.rng.Uint64() % uint64(n)) }

func (r *idmRandom) keys() []string {
	for {
		var out []string
		for _, s := range []string{"S", "U", "M"} {
			if r.pick(100) < 45 {
				out = append(out, s+strconv.Itoa(1+r.pick(r.nv)))
			}
		}
		if len(out) > 0 {
			return out
		}
	}
}

// current are the objects some record is under.
func (m *idmModel) current() []string {
	var out []string
	for _, x := range m.mem {
		if x.cur != "" && !slices.Contains(out, x.cur) {
			out = append(out, x.cur)
		}
	}
	sort.Strings(out)
	return out
}

// under are the records under an object, sorted.
func (m *idmModel) under(obj string) []string {
	var out []string
	for name, x := range m.mem {
		if x.cur == obj && len(m.recs[name].keys) > 0 {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// decisionOf is the row of a verdict about two objects the records are under now, with what the server keeps of them: the records that give the key that made an id (up to
// four; else the records under the object) and every key of the records under it.
func (m *idmModel) decisionOf(a, b, verdict, survivor string) idmDecision {
	if a > b {
		a, b = b, a
	}
	d := idmDecision{pair: [2]string{a, b}, verdict: verdict, survivor: survivor, reps: map[string][]string{}, keys: map[string][]idmKey{}}
	for _, o := range d.pair {
		under := m.under(o)
		var givers []string
		for _, name := range under {
			keys := m.recs[name].keys
			d.keys[o] = append(d.keys[o], keys...)
			if slices.ContainsFunc(keys, func(k idmKey) bool { return m.nat(k) == o }) {
				givers = append(givers, name)
			}
		}
		if len(givers) == 0 {
			givers = under
		}
		if len(givers) > 4 {
			givers = givers[:4]
		}
		d.reps[o], d.keys[o] = givers, m.sorted(d.keys[o])
	}
	return d
}

// decide adds a random decision that the check takes, and says what it was; ok is false when there is none to add.
func (r *idmRandom) decide() (idmDecision, bool) {
	ids := r.m.current()
	if len(ids) < 2 {
		return idmDecision{}, false
	}
	i := r.pick(len(ids))
	j := (i + 1 + r.pick(len(ids)-1)) % len(ids)
	verdict := []string{"same", "same", "different"}[r.pick(3)]
	d := r.m.decisionOf(ids[i], ids[j], verdict, ids[i])
	if slices.ContainsFunc(r.m.dec, func(x idmDecision) bool { return x.pair == d.pair }) || idmRefusal(r.m.dec, d) != "" {
		return idmDecision{}, false
	}
	return d, true
}

// step does one random operation and computes; it gives the decision it added, if it added one.
func (r *idmRandom) step() *idmDecision {
	var added *idmDecision
	switch c := r.pick(100); {
	case c < 45 || len(r.m.recs) == 0:
		name := string(rune('a' + r.pick(5)))
		keys := r.keys()
		r.m.set(name, keys...)
		r.log = append(r.log, "set "+name+" "+strings.Join(keys, " "))
	case c < 55:
		var names []string
		for name := range r.m.recs {
			names = append(names, name)
		}
		sort.Strings(names)
		name := names[r.pick(len(names))]
		delete(r.m.recs, name)
		r.log = append(r.log, "delete "+name)
	case c < 85:
		if d, ok := r.decide(); ok {
			r.m.dec = append(r.m.dec, d)
			added = &d
			r.log = append(r.log, d.verdict+" "+d.pair[0]+" "+d.pair[1]+" survivor "+d.survivor)
		}
	case len(r.m.dec) > 0:
		d := r.m.dec[r.pick(len(r.m.dec))]
		r.m.drop(d.pair[0], d.pair[1])
		r.log = append(r.log, "withdraw "+d.pair[0]+" "+d.pair[1])
	}
	r.m.compute()
	return added
}

func (m *idmModel) clone() *idmModel {
	out := idmNew(m.nat, m.order)
	for k, v := range m.recs {
		out.recs[k] = v
	}
	for k, v := range m.mem {
		x := *v
		out.mem[k] = &x
	}
	for k, v := range m.objs {
		x := *v
		out.objs[k] = &x
	}
	out.dec, out.seq, out.out = slices.Clone(m.dec), m.seq, m.out
	return out
}

// idmEvery runs the orders and hands every computed state to the check, with the state before its operation.
func idmEvery(t *testing.T, check func(before, after *idmModel, added *idmDecision) string) {
	t.Helper()
	for order := 0; order < *idmOrders; order++ {
		r := &idmRandom{m: idmPlain(), rng: kernel.NewSeededRng(uint64(1000 + order)), nv: 2 + order%2}
		for step := 0; step < 12; step++ {
			before := r.m.clone()
			added := r.step()
			if msg := check(before, r.m, added); msg != "" {
				t.Fatalf("order %d: %s\nthe operations:\n  %s\nthe state: %s", order, msg, strings.Join(r.log, "\n  "), r.m.view())
			}
		}
	}
}

// [REQ-2040]
func TestIdentityModelASecondComputingChangesNothingAndNoIDIsTakenTwice(t *testing.T) {
	idmEvery(t, func(_, after *idmModel, _ *idmDecision) string {
		again := after.clone()
		again.compute()
		if again.view() != after.view() {
			return "a second computing gives " + again.view()
		}
		seen := map[string]bool{}
		for _, b := range after.out {
			if seen[b.id] || b.rank == 7 {
				return "an id is taken twice, or a bundle has none: " + b.id
			}
			seen[b.id] = true
		}
		return ""
	})
}

// [REQ-2051] [REQ-2062]
func TestIdentityModelKeepsDifferentApartAndASameSplitsNothing(t *testing.T) {
	together := func(bs []idmBundle) map[[2]string]bool {
		out := map[[2]string]bool{}
		for _, b := range bs {
			for _, a := range b.recs {
				for _, c := range b.recs {
					out[[2]string{a, c}] = true
				}
			}
		}
		return out
	}
	idmEvery(t, func(_, after *idmModel, added *idmDecision) string {
		w := after.work()
		for _, e := range w.excl {
			for _, b := range after.out {
				has := func(side map[string]bool) bool {
					return slices.ContainsFunc(b.keys, func(k idmKey) bool { return side[k.String()] })
				}
				if has(e[0]) && has(e[1]) {
					return "the two sides of a decision of different are one bundle"
				}
			}
		}
		if added == nil || added.verdict != "same" || slices.ContainsFunc(after.dec, func(d idmDecision) bool { return d.verdict == "different" }) {
			return ""
		}
		without := after.clone()
		without.drop(added.pair[0], added.pair[1])
		without.compute()
		now := together(after.out)
		for pair := range together(without.out) {
			if !now[pair] {
				return "the decision of same split " + pair[0] + " from " + pair[1]
			}
		}
		return ""
	})
}

// [REQ-2044]
func TestIdentityModelAWithdrawnSameGivesTheIDsBackUnderTheConditionsOfTheADR(t *testing.T) {
	checked := 0
	idmEvery(t, func(before, after *idmModel, added *idmDecision) string {
		if added == nil || added.verdict != "same" || slices.Contains(after.contradicted, added.pair) {
			return ""
		}
		// the conditions of decision 3: the absorbed id is made from a key the absorbed object has (a key of its bundle), no other open object has the id of such a key, and none
		// of its records was moved by a merge before
		gone := added.absorbed()
		side := before.under(gone)
		own, others, moved := false, false, false
		for _, b := range before.out {
			if b.id != gone {
				continue
			}
			for _, k := range b.keys {
				id := before.nat(k)
				own = own || id == gone
				others = others || (id != gone && before.objs[id] != nil && before.objs[id].open)
			}
		}
		for _, name := range side {
			moved = moved || before.mem[name].pre != ""
		}
		if !own || others || moved {
			return ""
		}
		back := after.clone()
		back.drop(added.pair[0], added.pair[1])
		back.compute()
		checked++
		for _, name := range side {
			if got := back.mem[name].cur; got != gone {
				return "withdrawn, record " + name + " is under " + got + " and not under " + gone
			}
		}
		return ""
	})
	if checked == 0 {
		t.Error("no order met the conditions")
	}
}
