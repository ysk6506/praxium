package main

import (
	"slices"
	"sort"
	"strings"
)

// The reference model of the identity rules of ADR-0266: which records are one object, and which id that object has, computed from the records the sources give now, the
// decisions of people and the little memory of ids (decisions 2 to 4). It is a second, small writing of the rules that the property test holds the server against. It is
// test code only, it reads no index, no merge state and no history, and it computes the whole world every time. Every helper starts with idm.
//
// Not in the model: frozen objects (decision 8), the problems the server tells, the values and the links (identity_expect_pg_test.go makes those from the groups).

// idmKey is one identity key a record gives. Scheme is S (manufacturer and serial number), U (system uuid), M (BMC MAC) or C (the key of a child: its parent and its socket).
type idmKey struct{ scheme, value string }

func (k idmKey) String() string { return k.scheme + ":" + k.value }

// idmRec is one record: its keys, and what it declares of them (the previous key is compared by the declaration, so a child whose parent is merged keeps its key).
type idmRec struct {
	keys     []idmKey
	declared []string
}

// idmMem is the memory of one record: the object it is under, the object it was under before a merge moved it, and the keys it declared then.
type idmMem struct {
	cur, pre string
	prev     []string
}

// idmObj is an object that was ever made: the computing that first opened it and whether it is open.
type idmObj struct {
	from int
	open bool
}

// idmDecision is a row of the exceptions of identity. pair is sorted; reps are the representative records of each object and keys the keys each object had.
type idmDecision struct {
	pair              [2]string
	verdict, survivor string
	reps              map[string][]string
	keys              map[string][]idmKey
}

func (d idmDecision) absorbed() string {
	if d.pair[0] == d.survivor {
		return d.pair[1]
	}
	return d.pair[0]
}

// idmBundle is one group of keys with the records that give them: one object.
type idmBundle struct {
	keys []idmKey
	recs []string
	id   string
	rank int
}

// idmModel is the state: nat gives the id a key makes, order the text the keys of one scheme are ordered by (the key signature).
type idmModel struct {
	nat   func(idmKey) string
	order func(idmKey) string

	recs map[string]idmRec
	mem  map[string]*idmMem
	objs map[string]*idmObj
	dec  []idmDecision
	seq  int
	// asProgram leaves out the one sentence of the ADR the program the design was checked with does not have (decision 3: a side of a decision of different does not take the
	// id of the other object); only the replay against that program sets it
	asProgram bool
	// out are the bundles of the last computing, contradicted the rows of same that the data made impossible
	out          []idmBundle
	contradicted [][2]string
}

func idmNew(nat, order func(idmKey) string) *idmModel {
	return &idmModel{nat: nat, order: order, recs: map[string]idmRec{}, mem: map[string]*idmMem{}, objs: map[string]*idmObj{}}
}

var idmPriority = map[string]int{"S": 0, "U": 1, "M": 2, "C": 0}

func (m *idmModel) compare(a, b idmKey) int {
	if d := idmPriority[a.scheme] - idmPriority[b.scheme]; d != 0 {
		return d
	}
	return strings.Compare(m.order(a), m.order(b))
}

func (m *idmModel) sorted(keys []idmKey) []idmKey {
	out := slices.Clone(keys)
	slices.SortFunc(out, m.compare)
	return slices.Compact(out)
}

func (m *idmModel) min(keys []idmKey) idmKey { return slices.MinFunc(keys, m.compare) }

// idmUF is a union-find over strings.
type idmUF map[string]string

func (u idmUF) find(x string) string {
	for {
		p, ok := u[x]
		if !ok || p == x {
			return x
		}
		x = p
	}
}

func (u idmUF) union(a, b string) {
	if a, b = u.find(a), u.find(b); a != b {
		u[a] = b
	}
}

func (u idmUF) clone() idmUF {
	out := idmUF{}
	for k, v := range u {
		out[k] = v
	}
	return out
}

// idmWork is one computing.
type idmWork struct {
	m *idmModel
	// given are the keys some record gives, by their text; names are the records that give keys, sorted
	given map[string]idmKey
	names []string
	// places are the keys each object of a decision stands at (decision 4); excl the two sides of each decision of different
	places map[string]map[string]bool
	excl   [][2]map[string]bool
	diffs  [][2]string
	// uf joins the keys, data only those the records joined (the conflict of two strong keys is judged over these, decision 2.4)
	uf, data idmUF
}

func (m *idmModel) work() *idmWork {
	w := &idmWork{m: m, given: map[string]idmKey{}, places: map[string]map[string]bool{}, uf: idmUF{}, data: idmUF{}}
	for name, r := range m.recs {
		if len(r.keys) == 0 {
			continue
		}
		w.names = append(w.names, name)
		for _, k := range r.keys {
			w.given[k.String()] = k
		}
	}
	sort.Strings(w.names)
	slices.SortFunc(m.dec, func(a, b idmDecision) int { return slices.Compare(a.pair[:], b.pair[:]) })
	for _, d := range m.dec {
		for _, o := range d.pair {
			w.places[o] = w.placesOf(o)
		}
	}
	for _, d := range m.dec {
		if d.verdict != "different" {
			continue
		}
		a, b := d.pair[0], d.pair[1]
		w.diffs = append(w.diffs, d.pair)
		w.excl = append(w.excl, [2]map[string]bool{idmMinus(w.places[a], w.places[b]), idmMinus(w.places[b], w.places[a])})
	}
	return w
}

func idmMinus(a, b map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		if !b[k] {
			out[k] = true
		}
	}
	return out
}

// placesOf is where an object of a decision stands (decision 4): the key that made its id; else, row by row, the keys of its representative records, or its other keys.
func (w *idmWork) placesOf(obj string) map[string]bool {
	for text, k := range w.given {
		if w.m.nat(k) == obj {
			return map[string]bool{text: true}
		}
	}
	out := map[string]bool{}
	for _, d := range w.m.dec {
		if d.pair[0] != obj && d.pair[1] != obj {
			continue
		}
		found := false
		for _, name := range d.reps[obj] {
			if r, ok := w.m.recs[name]; ok && len(r.keys) > 0 {
				out[w.m.min(r.keys).String()], found = true, true
			}
		}
		if found {
			continue
		}
		for _, k := range d.keys[obj] {
			if _, ok := w.given[k.String()]; ok {
				out[k.String()] = true
			}
		}
	}
	return out
}

// join joins the keys of each tree of the decisions of same first, but not one that would bring two sides of a decision of different together (decision 2.2).
func (w *idmWork) joinDecisions() {
	tree := idmUF{}
	w.m.contradicted = nil
	for _, d := range w.m.dec {
		if d.verdict != "same" {
			continue
		}
		t2, k2 := tree.clone(), w.uf.clone()
		t2.union(d.pair[0], d.pair[1])
		var keys []string
		for o, at := range w.places {
			if t2.find(o) == t2.find(d.pair[0]) {
				for k := range at {
					keys = append(keys, k)
				}
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			k2.union(keys[0], k)
		}
		if w.breaks(t2, k2) {
			w.m.contradicted = append(w.m.contradicted, d.pair)
			continue
		}
		tree, w.uf = t2, k2
	}
}

func (w *idmWork) breaks(tree, keys idmUF) bool {
	for _, p := range w.diffs {
		if tree.find(p[0]) == tree.find(p[1]) {
			return true
		}
	}
	for _, e := range w.excl {
		for a := range e[0] {
			for b := range e[1] {
				if keys.find(a) == keys.find(b) {
					return true
				}
			}
		}
	}
	return false
}

func (w *idmWork) meetsDifferent(a, b string) bool {
	fa, fb := w.uf.find(a), w.uf.find(b)
	for _, e := range w.excl {
		one, two := idmRoots(w.uf, e[0]), idmRoots(w.uf, e[1])
		if (one[fa] && two[fb]) || (two[fa] && one[fb]) {
			return true
		}
	}
	return false
}

func idmRoots(u idmUF, keys map[string]bool) map[string]bool {
	out := map[string]bool{}
	for k := range keys {
		out[u.find(k)] = true
	}
	return out
}

// conflicts says the two groups the records made have strong keys of one scheme with other values (decision 2.4).
func (w *idmWork) conflicts(a, b string) bool {
	fa, fb := w.data.find(a), w.data.find(b)
	if fa == fb {
		return false
	}
	side := map[string]int{}
	for text, k := range w.given {
		if k.scheme != "S" && k.scheme != "U" {
			continue
		}
		switch w.data.find(text) {
		case fa:
			side[k.scheme] |= 1
		case fb:
			side[k.scheme] |= 2
		}
	}
	return side["S"] == 3 || side["U"] == 3
}

// joinRecords connects the keys the records give, one by one, in the order of the keys (decision 2.4).
func (w *idmWork) joinRecords() {
	type edge struct {
		a, b idmKey
		rec  string
	}
	var edges []edge
	for _, name := range w.names {
		keys := w.m.sorted(w.m.recs[name].keys)
		for _, k := range keys[1:] {
			edges = append(edges, edge{keys[0], k, name})
		}
	}
	slices.SortStableFunc(edges, func(x, y edge) int {
		if d := w.m.compare(x.a, y.a); d != 0 {
			return d
		}
		return w.m.compare(x.b, y.b)
	})
	for _, e := range edges {
		a, b := e.a.String(), e.b.String()
		apart := w.uf.find(a) != w.uf.find(b) || w.data.find(a) != w.data.find(b)
		if apart && !w.meetsDifferent(a, b) && !w.conflicts(a, b) {
			w.uf.union(a, b)
			w.data.union(a, b)
		}
	}
}

// bundles are the groups that have records, in the order of their first key.
func (w *idmWork) bundles() []idmBundle {
	groups := map[string]*idmBundle{}
	for text, k := range w.given {
		root := w.uf.find(text)
		if groups[root] == nil {
			groups[root] = &idmBundle{}
		}
		groups[root].keys = append(groups[root].keys, k)
	}
	for _, name := range w.names {
		g := groups[w.uf.find(w.m.min(w.m.recs[name].keys).String())]
		g.recs = append(g.recs, name)
	}
	var out []idmBundle
	for _, g := range groups {
		if len(g.recs) > 0 {
			g.keys = w.m.sorted(g.keys)
			out = append(out, *g)
		}
	}
	slices.SortFunc(out, func(a, b idmBundle) int { return w.m.compare(a.keys[0], b.keys[0]) })
	return out
}

// compute is one computing and its application: it gives every bundle an id (decision 3) and updates the memory.
func (m *idmModel) compute() {
	m.seq++
	w := m.work()
	w.joinDecisions()
	w.joinRecords()
	bs := w.bundles()
	kept := m.forget()
	a := &idmAssign{w: w, bs: bs, kept: kept, taken: map[string]bool{}, roots: w.treeRoots(bs)}
	a.run()
	m.remember(bs, kept, a.taken)
	m.out = bs
}

// forget drops the memory of records that are gone and the id before a merge of a record that has none of its previous keys; it says which records have one.
func (m *idmModel) forget() map[string]bool {
	for name := range m.mem {
		if _, ok := m.recs[name]; !ok {
			delete(m.mem, name)
		}
	}
	kept := map[string]bool{}
	for name, r := range m.recs {
		if len(r.keys) == 0 {
			continue
		}
		if m.mem[name] == nil {
			m.mem[name] = &idmMem{}
		}
		mem := m.mem[name]
		kept[name] = slices.ContainsFunc(r.declared, func(k string) bool { return slices.Contains(mem.prev, k) })
		if !kept[name] {
			mem.pre = ""
		}
	}
	return kept
}

// roots are, for each bundle, the survivors of the trees of same that stand in it.
func (w *idmWork) treeRoots(bs []idmBundle) []map[string]bool {
	up := map[string]string{}
	for _, d := range w.m.dec {
		if d.verdict == "same" && !slices.Contains(w.m.contradicted, d.pair) {
			up[d.absorbed()] = d.survivor
		}
	}
	root := func(o string) string {
		for up[o] != "" {
			o = up[o]
		}
		return o
	}
	nodes := map[string]bool{}
	for o, s := range up {
		nodes[o], nodes[s] = true, true
	}
	out := make([]map[string]bool, len(bs))
	for i, b := range bs {
		out[i] = map[string]bool{}
		for o := range nodes {
			if slices.ContainsFunc(b.keys, func(k idmKey) bool { return w.places[o][k.String()] }) {
				out[i][root(o)] = true
			}
		}
	}
	return out
}

// idmAssign gives the ids, rank by rank over every bundle.
type idmAssign struct {
	w     *idmWork
	bs    []idmBundle
	kept  map[string]bool
	taken map[string]bool
	roots []map[string]bool
}

// idmRanks are the ranks of the candidates of an id: the root of a tree, an open id of a key, the object the records are under, the id before a merge, a closed id of a key.
var idmRanks = []int{1, 2, 3, 5, 4}

func (a *idmAssign) run() {
	for _, rank := range idmRanks {
		for i := range a.bs {
			if a.bs[i].id == "" {
				a.take(i, rank, a.candidates(i, rank))
			}
		}
	}
	for i := range a.bs {
		if a.bs[i].id == "" {
			a.fresh(i)
		}
	}
}

func (a *idmAssign) take(i, rank int, list []string) {
	m := a.w.m
	var free []string
	for _, o := range list {
		if !a.taken[o] && (a.w.m.asProgram || !a.banned(i, o)) {
			free = append(free, o)
		}
	}
	if len(free) == 0 {
		return
	}
	best := slices.MinFunc(free, func(x, y string) int {
		if d := m.objs[x].from - m.objs[y].from; d != 0 {
			return d
		}
		return strings.Compare(x, y)
	})
	a.bs[i].id, a.bs[i].rank, a.taken[best] = best, rank, true
}

// banned says the object is on the other side of a decision of different from the bundle (decision 3).
func (a *idmAssign) banned(i int, obj string) bool {
	w := a.w
	for n, p := range w.diffs {
		for side := 0; side < 2; side++ {
			if p[1-side] == obj && slices.ContainsFunc(a.bs[i].keys, func(k idmKey) bool { return w.excl[n][side][k.String()] }) {
				return true
			}
		}
	}
	return false
}

func (a *idmAssign) candidates(i, rank int) (out []string) {
	m, b := a.w.m, a.bs[i]
	switch rank {
	case 1:
		for o := range a.roots[i] {
			if m.objs[o] != nil {
				out = append(out, o)
			}
		}
	case 2, 4:
		for _, k := range b.keys {
			if o := m.objs[m.nat(k)]; o != nil && o.open == (rank == 2) {
				out = append(out, m.nat(k))
			}
		}
	case 3:
		return a.current(b)
	default:
		return a.before(i, b)
	}
	return out
}

// current are the open objects that hold a record that kept a key and a record that was there before any merge (rank 3).
func (a *idmAssign) current(b idmBundle) (out []string) {
	m := a.w.m
	kept, own := map[string]bool{}, map[string]bool{}
	for _, name := range b.recs {
		mem := m.mem[name]
		if a.kept[name] && mem.cur != "" {
			kept[mem.cur] = true
		}
		if mem.pre == "" {
			own[mem.cur] = true
		}
	}
	for o := range kept {
		if own[o] && m.objs[o].open {
			out = append(out, o)
		}
	}
	return out
}

// before are the ids the records had before a merge, without the id of a key another bundle has (rank 5 of the list, the fourth of the ADR).
func (a *idmAssign) before(i int, b idmBundle) (out []string) {
	m := a.w.m
	others := map[string]bool{}
	for j, other := range a.bs {
		if j != i {
			for _, k := range other.keys {
				others[m.nat(k)] = true
			}
		}
	}
	for _, name := range b.recs {
		if pre := m.mem[name].pre; pre != "" && !others[pre] {
			out = append(out, pre)
		}
	}
	return out
}

// fresh gives a bundle that has no candidate the id of a key: the first of the survivor's keys, else the first of its own.
func (a *idmAssign) fresh(i int) {
	m, b := a.w.m, a.bs[i]
	var order []idmKey
	roots := make([]string, 0, len(a.roots[i]))
	for r := range a.roots[i] {
		roots = append(roots, r)
	}
	sort.Strings(roots)
	for _, r := range roots {
		var base []idmKey
		for _, k := range b.keys {
			if a.w.places[r][k.String()] {
				base = append(base, k)
			}
		}
		if len(base) > 0 {
			order = []idmKey{m.min(base)}
			break
		}
	}
	for _, k := range append(order, b.keys...) {
		if id := m.nat(k); !a.taken[id] {
			a.bs[i].id, a.bs[i].rank, a.taken[id] = id, 6, true
			return
		}
	}
	a.bs[i].id, a.bs[i].rank = "no-id:"+b.keys[0].String(), 7
}

// remember writes the memory the next computing reads: the object each record is under, the id before a merge and the keys declared; and the objects that are open.
func (m *idmModel) remember(bs []idmBundle, kept, taken map[string]bool) {
	for _, b := range bs {
		for _, name := range b.recs {
			mem := m.mem[name]
			if mem.cur != "" && b.id != mem.cur && !taken[mem.cur] && kept[name] && mem.pre == "" {
				mem.pre = mem.cur
			}
			if mem.pre == b.id {
				mem.pre = ""
			}
			mem.cur, mem.prev = b.id, m.recs[name].declared
		}
	}
	for id, o := range m.objs {
		o.open = taken[id]
	}
	for id := range taken {
		if m.objs[id] == nil {
			m.objs[id] = &idmObj{from: m.seq, open: true}
		}
	}
}

// idmRefusal is the code the check of a new row gives against the rows there are (decision 5), "" for a row that is taken.
func idmRefusal(rows []idmDecision, add idmDecision) string {
	tree, gone := idmUF{}, map[string]bool{}
	for _, d := range append(slices.Clone(rows), add) {
		if d.verdict != "same" {
			continue
		}
		if tree.find(d.pair[0]) == tree.find(d.pair[1]) {
			return "identity_exceptions.row.already_same"
		}
		if gone[d.absorbed()] {
			return "identity_exceptions.row.merged_twice"
		}
		tree.union(d.pair[0], d.pair[1])
		gone[d.absorbed()] = true
	}
	for _, d := range append(slices.Clone(rows), add) {
		if d.verdict == "different" && tree.find(d.pair[0]) == tree.find(d.pair[1]) {
			return "identity_exceptions.row.contradiction"
		}
	}
	return ""
}
