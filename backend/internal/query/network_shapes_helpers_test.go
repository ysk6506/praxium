package query

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The tests of network_shapes_*_test.go ask what the standard model and the impact calculation make of the
// network shapes that real data centers have. Each shape builds a small invented graph, asks failure
// questions, and states the answer the calculation gives today next to the answer reality gives. A question
// whose two answers differ names the kind of gap (see nsQ.cause). The shapes are generic: no product, no
// vendor and no organization is meant by any name here.

// nsWorld is a small invented network on the standard model.
type nsWorld struct {
	t    *testing.T
	r    *rig
	tp   *itTopo
	skip map[string]bool
	cnt  map[string]int
}

func newNS(t *testing.T) *nsWorld {
	t.Helper()
	r := newRig(t, false)
	w := &nsWorld{t: t, r: r, tp: newItTopo(r), skip: map[string]bool{}, cnt: map[string]int{}}
	for _, s := range []string{"Interface", "Transceiver", "Cable", "PatchPort", "PowerSupply"} {
		w.skip[s] = true
	}
	return w
}

// obj adds an object; parent is the object its key needs, when the type's key has one.
func (w *nsWorld) obj(typ, name, parent string, attrs ...itAttr) string {
	w.t.Helper()
	return w.tp.itAdd(typ, name, parent, attrs...)
}

// set adds an object that is named by its members, such as a pair of switches.
func (w *nsWorld) set(typ, name string, members []string, attrs ...itAttr) string {
	w.t.Helper()
	return w.tp.itAddSet(typ, name, members, attrs...)
}

// link adds a link of grade fact.
func (w *nsWorld) link(typ, from, to string) {
	w.t.Helper()
	w.tp.itFactLink(typ, from, to)
}

// part adds a PART_OF link from a part to its whole.
func (w *nsWorld) part(part, whole string) { w.link("PART_OF", part, whole) }

// member makes every object a member of the group.
func (w *nsWorld) member(group string, members ...string) {
	w.t.Helper()
	for _, m := range members {
		w.link("MEMBER_OF", m, group)
	}
}

// group adds a redundancy group of a type with min_alive.
func (w *nsWorld) group(typ, name string, minAlive int, parent string, attrs ...itAttr) string {
	w.t.Helper()
	return w.obj(typ, name, parent, append([]itAttr{itFact("min_alive", int64(minAlive))}, attrs...)...)
}

// load applies what was built.
func (w *nsWorld) load() { w.t.Helper(); w.tp.itLoad() }

// tryLink applies one link to the loaded graph and returns the error of the model check, if any.
func (w *nsWorld) tryLink(typ, from, to string) error {
	w.t.Helper()
	lt, ok := w.r.reg.LinkTypeByName(typ)
	if !ok {
		w.t.Fatalf("no link type %s", typ)
	}
	b := graph.Batch{Kind: graph.BatchSync, SourceID: "probe"}
	b.Links = append(b.Links, graph.LinkUpsert{Type: lt.ID, Src: w.tp.ids[from], Dst: w.tp.ids[to], Grade: model.GradeFact, Basis: model.BasisConfigured})
	_, err := w.r.a.Apply(w.r.ctx, w.r.kg.ID, w.r.lease, b)
	return err
}

// nsAns is an answer of impact with the names of the objects.
type nsAns struct {
	res    map[string]string
	typ    map[string]string
	groups map[string]GroupTouched
	spof   map[string]bool
	effect map[string]string
}

// ask runs a downstream question with the facts-only reading (every link of these graphs is a fact).
func (w *nsWorld) ask(in ImpactInput) nsAns {
	w.t.Helper()
	in.Mode = ModeFactsOnly
	a := itImpactOf(w.r, in)
	out := nsAns{res: map[string]string{}, typ: map[string]string{}, groups: map[string]GroupTouched{}}
	for _, it := range a.Data.FactsOnly.Items {
		out.res[it.DisplayName] = it.Result
		out.typ[it.DisplayName] = it.ObjectType
	}
	for _, g := range a.Data.FactsOnly.GroupsTouched {
		out.groups[g.DisplayName] = g
	}
	return out
}

// askUp runs the upstream question: which dependencies of the target are single points of failure.
func (w *nsWorld) askUp(target string) nsAns {
	w.t.Helper()
	in := ImpactInput{Direction: DirectionUpstream, TargetObjectID: w.tp.itID(target), Mode: ModeFactsOnly}
	a := itImpactOf(w.r, in)
	out := nsAns{res: map[string]string{}, typ: map[string]string{}, spof: map[string]bool{}, effect: map[string]string{}}
	for _, it := range a.Data.Upstream.Items {
		out.typ[it.DisplayName] = it.ObjectType
		out.spof[it.DisplayName] = it.SinglePointOfFailure
		out.effect[it.DisplayName] = it.Effects[ModeFactsOnly]
	}
	return out
}

// show lists the answer as "name=result" in name order, without the types in skip.
func (a nsAns) show(skip map[string]bool) string {
	var out []string
	for n, r := range a.res {
		if !skip[a.typ[n]] {
			out = append(out, n+"="+r)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// showUp lists the single points of failure of an upstream answer, and what a dependency that is not one does.
func (a nsAns) showUp(skip map[string]bool) string {
	var out []string
	for n, s := range a.spof {
		if skip[a.typ[n]] {
			continue
		}
		if s {
			out = append(out, n+"=spof")
		} else if e := a.effect[n]; e != "" && e != "none" {
			out = append(out, n+"="+e)
		}
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// The kinds of gap that a wrong answer is put down to (the task's sorting).
const (
	gapGuidance     = "가"   // the model can say it; how to say it is not decided
	gapModel        = "나"   // a type, an end of a link, an enum value or a property is missing
	gapConnectivity = "다-1" // the connectivity calculation of kg-queries.md 5.3 would answer it
	gapMeaning      = "다-2" // the design has no meaning for it (capacity, partial loss, overlay on underlay)
	gapPrinciple    = "라"   // the answer would need a calculation per type or per product
)

// nsQ is one failure question. got is what the calculation answers today. real is empty (or "=") when that is
// what reality answers too, and otherwise says in words what reality answers; cause then says why they differ.
type nsQ struct {
	shape string
	name  string
	dead  []string
	site  []string
	cut   []string
	up    string
	skip  []string
	got   string
	real  string
	cause string
}

// run asks the question, requires the answer to be got, and logs the verdict for the tally of the report.
func (w *nsWorld) run(q nsQ) {
	w.t.Helper()
	skip := w.skip
	if len(q.skip) > 0 {
		skip = map[string]bool{}
		for _, s := range q.skip {
			skip[s] = true
		}
	}
	var got string
	if q.up != "" {
		// the groups themselves are not physical things that fail alone
		up := map[string]bool{"MlagDomain": true, "Lag": true, "EcmpGroup": true, "HaPair": true, "VirtualChassis": true, "QuorumGroup": true, "RoutingSession": true}
		for k := range skip {
			up[k] = true
		}
		got = w.askUp(q.up).showUp(up)
	} else {
		in := ImpactInput{Dead: w.tp.itIDs(q.dead...), SiteFailure: w.tp.itIDs(q.site...)}
		if len(q.dead) == 0 {
			in.Dead = nil
		}
		if len(q.site) == 0 {
			in.SiteFailure = nil
		}
		for _, c := range q.cut {
			p := strings.Split(c, ">")
			in.DeadLinks = append(in.DeadLinks, w.tp.itLinkID(p[0], p[1], p[2]))
		}
		got = w.ask(in).show(skip)
	}
	if got != q.got {
		w.t.Errorf("%s %s:\n got %q\nwant %q", q.shape, q.name, got, q.got)
	}
	verdict := "right"
	if q.real != "" && q.real != "=" {
		verdict = "wrong"
		if q.cause == "" {
			w.t.Errorf("%s %s: the answer differs from reality but names no cause", q.shape, q.name)
		}
	}
	w.t.Logf("NSQ|%s|%s|%s|%s", q.shape, q.name, verdict, q.cause)
}

// nsLinkOK says, for the tally of what can be said, whether a link passes the model check.
func (w *nsWorld) nsLinkOK(shape, what, typ, from, to string) bool {
	w.t.Helper()
	err := w.tryLink(typ, from, to)
	if c := kernel.CodeOf(err); err != nil && c != graph.CodeBindingMissing && c != graph.CodeCardinality {
		w.t.Fatalf("%s: the link was refused for another reason than the model's check (binding, cardinality): %v", what, err)
	}
	w.t.Logf("NSL|%s|%s|%s|%v", shape, what, typ, err == nil)
	return err == nil
}

func nsNames(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return out
}

// bindOK says whether the standard model has a binding of the link type from the source type to the
// destination type: the check the applier makes for every link (CodeBindingMissing).
func nsBind(t *testing.T, reg *model.Registry, link, src, dst string) bool {
	t.Helper()
	lt, ok := reg.LinkTypeByName(link)
	s, ok2 := reg.ObjectTypeByName(src)
	d, ok3 := reg.ObjectTypeByName(dst)
	if !ok || !ok2 || !ok3 {
		t.Fatalf("unknown name in %s %s %s", link, src, dst)
	}
	_, found := reg.BindingFor(s.ID, d.ID, lt.ID)
	return found
}

// nsAdd is a binding that a variant of the standard model gets on top of the standard one: the fix that a
// question names, applied to a copy in memory, so that a test can tell whether the fix is enough.
type nsAdd struct {
	link, from, to string
	constraints    map[string][]string
}

// newNSVariant is newNS on a copy of the standard model with the bindings added. The standard model itself
// is not changed.
func newNSVariant(t *testing.T, adds ...nsAdd) *nsWorld {
	t.Helper()
	r := newRigWith(t, func(t *testing.T, fx *graph.Fixture) *model.Registry {
		defs := fx.Reg.Definitions().Clone()
		for _, a := range adds {
			addBinding(t, &defs, a)
		}
		reg, err := model.NewRegistry(defs)
		if err != nil {
			t.Fatalf("variant: %v", err)
		}
		return reg
	})
	w := &nsWorld{t: t, r: r, tp: newItTopo(r), skip: map[string]bool{}, cnt: map[string]int{}}
	for _, s := range []string{"Interface", "Transceiver", "Cable", "PatchPort", "PowerSupply"} {
		w.skip[s] = true
	}
	return w
}

func addBinding(t *testing.T, defs *model.Definitions, a nsAdd) {
	t.Helper()
	typeID := func(name string) string {
		for _, ot := range defs.ObjectTypes {
			if ot.Name == name {
				return ot.ID.String()
			}
		}
		t.Fatalf("variant: no type %s", name)
		return ""
	}
	for i := range defs.LinkTypes {
		lt := &defs.LinkTypes[i]
		if lt.Name != a.link {
			continue
		}
		id, err := kernel.ParseID[model.BindingKind]("bd.variant." + strings.ToLower(a.link) + "." + a.from + "." + a.to)
		if err != nil {
			t.Fatal(err)
		}
		lt.Bindings = append(lt.Bindings, model.Binding{ID: id, From: model.Endpoint{Kind: model.EndpointType, Ref: typeID(a.from)},
			To: model.Endpoint{Kind: model.EndpointType, Ref: typeID(a.to)}, Cardinality: model.CardManyToMany, ParamConstraints: a.constraints})
		return
	}
	t.Fatalf("variant: no link type %s", a.link)
}

// ifc adds an interface that is part of a device.
func (w *nsWorld) ifc(dev, name string) string {
	w.t.Helper()
	n := dev + ">" + name
	w.obj("Interface", n, dev)
	w.part(n, dev)
	return n
}

// wire cables a new port of a to a new port of b (CABLED_TO) and returns the two ports.
func (w *nsWorld) wire(a, b string) (string, string) {
	w.t.Helper()
	w.cnt[a+"|"+b]++
	k := fmt.Sprintf("%s#%d", b, w.cnt[a+"|"+b])
	pa := w.ifc(a, k)
	pb := w.ifc(b, strings.Replace(k, b, a, 1))
	w.link("CABLED_TO", pa, pb)
	return pa, pb
}

// sessions makes a routing session between two devices: it needs the port of each end, and a group may count it.
func (w *nsWorld) session(a, b string) string {
	w.t.Helper()
	pa, pb := w.wire(a, b)
	s := "bgp:" + a + "-" + b
	w.obj("RoutingSession", s, a)
	w.link("PEERS_VIA", s, pa)
	w.link("PEERS_VIA", s, pb)
	return s
}

// srv adds a server.
func (w *nsWorld) srv(name string) string { return w.obj("PhysicalServer", name, "") }

// sw adds a switch.
func (w *nsWorld) sw(names ...string) {
	for _, n := range names {
		w.obj("Switch", n, "")
	}
}

// linkWith adds a link of grade fact with an attribute of the link type given by its number.
func (w *nsWorld) linkWith(typ, from, to string, attrNo int, value any) {
	w.t.Helper()
	lt, ok := w.r.reg.LinkTypeByName(typ)
	if !ok {
		w.t.Fatalf("no link type %s", typ)
	}
	w.tp.batch.Links = append(w.tp.batch.Links, graph.LinkUpsert{Type: lt.ID, Src: w.tp.ids[from], Dst: w.tp.ids[to], Grade: model.GradeFact,
		Basis: model.BasisConfigured, Attrs: map[int]graph.Attr{attrNo: {Value: value, Grade: model.GradeFact, Basis: model.BasisConfigured}}})
}

// attrNetworkRole is the number of the property network_role of UPLINKED_VIA.
const attrNetworkRole = 687
