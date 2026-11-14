package query

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The storage_shapes tests are a survey, not a specification. Each file builds small invented graphs of one
// storage configuration (a block array, a scale-out NAS, a hyperconverged cluster ...) on the standard model as it
// stands, asks failure questions with the calculation as it stands, and asserts what comes back. Where the answer
// is not what the real configuration would do, the test still asserts the answer of today and says in the
// question what reality would give ("real") and why the two differ ("gap"), so that a later change of the model or
// of the calculation has a measured starting point. Nothing here changes the model or the calculation.
//
// A gap is one of four kinds:
//
//	"a": the model can say it, but nothing says how (guidance)
//	"b": the model has no type, binding, enum value or property for it (definition data)
//	"c": the calculation cannot answer with its current meaning (calculation)
//	"d": it would need a calculation that differs by type or product (modeling principle)

// shape is one configuration under test: a name for the log, the rig and the topology being built.
type shape struct {
	t   *testing.T
	cfg string
	r   *rig
	tp  *itTopo
	// loose leaves out the PART_OF link from a group to the array it belongs to. The key of the group still names the
	// array (the key needs the context), but the array no longer needs the group (the binding says it does, hard).
	loose bool
}

func newShape(t *testing.T, cfg string) *shape {
	t.Helper()
	r := newRig(t, false)
	return &shape{t: t, cfg: cfg, r: r, tp: newItTopo(r)}
}

// add creates an object; parent is what the identity key of the type needs (see itAdd).
func (s *shape) add(typ, name, parent string, attrs ...itAttr) {
	s.t.Helper()
	s.tp.itAdd(typ, name, parent, attrs...)
}

// addAll creates several objects of one type with the same parent.
func (s *shape) addAll(typ, parent string, names ...string) {
	s.t.Helper()
	for _, n := range names {
		s.tp.itAdd(typ, n, parent)
	}
}

// link adds a link of a link type at the grade fact; links from several names to one name are written as a list.
func (s *shape) link(typ, to string, from ...string) {
	s.t.Helper()
	for _, f := range from {
		s.tp.itFactLink(typ, f, to)
	}
}

// group adds a redundancy group of the given type with min_alive and mode, and makes the members join it.
func (s *shape) group(typ, name, parent, mode string, k int, members ...string) {
	s.t.Helper()
	s.groupWith(typ, name, parent, mode, k, nil, members...)
}

// groupWith is group with more attributes on the group (threshold_kind, for one).
func (s *shape) groupWith(typ, name, parent, mode string, k int, extra []itAttr, members ...string) {
	s.t.Helper()
	attrs := append([]itAttr{itFact("min_alive", int64(k)), itFact("mode", mode)}, extra...)
	s.tp.itAdd(typ, name, parent, attrs...)
	s.link("MEMBER_OF", name, members...)
}

// groupOf links groups to the whole that their keys name, unless the shape is loose.
func (s *shape) groupOf(whole string, groups ...string) {
	s.t.Helper()
	if !s.loose {
		s.link("PART_OF", whole, groups...)
	}
}

// load applies the batch and returns what the model check says; the batch is emptied either way.
func (s *shape) load() error {
	s.t.Helper()
	_, err := s.r.a.Apply(s.r.ctx, s.r.kg.ID, s.r.lease, s.tp.batch)
	s.tp.batch = graph.Batch{Kind: graph.BatchSync, SourceID: "topo"}
	return err
}

// mustLoad applies the batch and fails when the model refuses it.
func (s *shape) mustLoad() {
	s.t.Helper()
	if err := s.load(); err != nil {
		s.t.Fatalf("%s: the model refuses the shape: %v", s.cfg, err)
	}
}

// mustRefuse applies the batch and fails unless the model refuses it with the given text in the reason.
func (s *shape) mustRefuse(reason string) {
	s.t.Helper()
	err := s.load()
	if err == nil {
		s.t.Fatalf("%s: the model accepts what it was expected to refuse (%s)", s.cfg, reason)
	}
	if !strings.Contains(err.Error(), reason) {
		s.t.Fatalf("%s: refused for another reason than %q: %v", s.cfg, reason, err)
	}
	s.t.Logf("SHAPE|%s|model|refused|%s", s.cfg, err)
}

// q is one downstream failure question: what dies, the answer of today, what reality gives, and the kind of gap.
// An answer is a list of "name=result" of the facts-only reading; names that are not in it are not affected.
type q struct {
	name string
	dead []string
	// site are objects that fail with everything contained in them (site_failure).
	site []string
	got  []string
	real []string
	gap  string
}

// sorted returns a sorted copy, so that an answer is written down in any order.
func sorted(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func (s *shape) names(res map[string]string) []string {
	out := make([]string, 0, len(res))
	for k, v := range res {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

func (s *shape) ask(x q) []string {
	s.t.Helper()
	in := ImpactInput{Dead: s.tp.itIDs(x.dead...), SiteFailure: s.tp.itIDs(x.site...), Mode: ModeFactsOnly}
	a := itImpactOf(s.r, in)
	return s.names(itResults(a.Data.FactsOnly))
}

// run asks the questions and asserts the answers of today; it logs one line per question for the survey.
func (s *shape) run(qs ...q) {
	s.t.Helper()
	for _, x := range qs {
		got := s.ask(x)
		if x.got == nil || strings.Join(got, ",") != strings.Join(sorted(x.got), ",") {
			s.t.Errorf("%s / %s:\n got %#v\nwant %#v", s.cfg, x.name, got, x.got)
			continue
		}
		s.verdict("down", x.name, x.real, x.got, x.gap)
	}
}

func (s *shape) verdict(dir, name string, real, got []string, gap string) {
	s.t.Helper()
	switch {
	case real == nil && gap == "":
		s.t.Logf("SHAPE|%s|%s|%s|ok|", s.cfg, dir, name)
	case real == nil || gap == "":
		s.t.Fatalf("%s / %s: a question that differs from reality needs both the real answer and the kind of gap", s.cfg, name)
	default:
		s.t.Logf("SHAPE|%s|%s|%s|gap(%s)|real=%v|got=%v", s.cfg, dir, name, gap, real, got)
	}
}

// up is one upward question: what the target stands on, as the objects whose failure alone takes it down.
type up struct {
	name   string
	target string
	got    []string
	real   []string
	gap    string
}

// spof lists the objects whose failure alone takes the target down, facts-only reading.
func (s *shape) spof(target string) []string {
	s.t.Helper()
	in := ImpactInput{Direction: DirectionUpstream, TargetObjectID: s.tp.itID(target), Mode: ModeFactsOnly}
	in.Common = s.r.common(func(c *Common) { c.Limit = 1000 })
	a, err := s.r.eng.Impact(s.r.ctx, in, AllowAll())
	if err != nil {
		s.t.Fatalf("impact up: %v", err)
	}
	var out []string
	for _, it := range a.Data.Upstream.Items {
		if it.SinglePointOfFailure {
			out = append(out, it.DisplayName)
		}
	}
	sort.Strings(out)
	if out == nil {
		out = []string{}
	}
	return out
}

// reaches lists everything the target stands on, down to the one that is nearest; the names only.
func (s *shape) reaches(target string) []string {
	s.t.Helper()
	in := ImpactInput{Direction: DirectionUpstream, TargetObjectID: s.tp.itID(target), Mode: ModeFactsOnly}
	in.Common = s.r.common(func(c *Common) { c.Limit = 1000 })
	a, err := s.r.eng.Impact(s.r.ctx, in, AllowAll())
	if err != nil {
		s.t.Fatalf("impact up: %v", err)
	}
	out := []string{}
	for _, it := range a.Data.Upstream.Items {
		out = append(out, it.DisplayName)
	}
	sort.Strings(out)
	return out
}

// runUp asks the upward questions.
func (s *shape) runUp(qs ...up) {
	s.t.Helper()
	for _, x := range qs {
		got := s.spof(x.target)
		if x.got == nil || strings.Join(got, ",") != strings.Join(sorted(x.got), ",") {
			s.t.Errorf("%s / %s:\n got %#v\nwant %#v", s.cfg, x.name, got, x.got)
			continue
		}
		s.verdict("up", x.name, x.real, x.got, x.gap)
	}
}

// bound is a link the configuration would like to use, with whether the standard model allows it between those types.
type bound struct {
	link, from, to string
	allowed        bool
	gap            string
	why            string
}

// checkBindings asserts which links the model allows between two types (the model's own check, not a copy of it).
func (s *shape) checkBindings(rows ...bound) {
	s.t.Helper()
	reg := s.r.reg
	for _, b := range rows {
		lt, ok := reg.LinkTypeByName(b.link)
		from, ok1 := reg.ObjectTypeByName(b.from)
		to, ok2 := reg.ObjectTypeByName(b.to)
		if !ok || !ok1 || !ok2 {
			s.t.Fatalf("%s: unknown name in %v", s.cfg, b)
		}
		_, found := reg.BindingFor(from.ID, to.ID, lt.ID)
		if found != b.allowed {
			s.t.Fatalf("%s: %s %s -> %s: the model allows it = %v, expected %v", s.cfg, b.link, b.from, b.to, found, b.allowed)
		}
		verdict := "allowed"
		if !found {
			verdict = fmt.Sprintf("refused|gap(%s)|%s", b.gap, b.why)
		}
		s.t.Logf("SHAPE|%s|binding|%s %s->%s|%s", s.cfg, b.link, b.from, b.to, verdict)
	}
}

// failoverOf reads the failover_to constraint of the binding a link would use between two types: which group types
// may take the source over when the target fails. Empty means the binding names none, and the calculation reads the
// edge as a plain dependency.
func (s *shape) failoverOf(link, from, to string) []string {
	s.t.Helper()
	reg := s.r.reg
	lt, ok := reg.LinkTypeByName(link)
	f, ok1 := reg.ObjectTypeByName(from)
	d, ok2 := reg.ObjectTypeByName(to)
	if !ok || !ok1 || !ok2 {
		s.t.Fatalf("%s: unknown name in %s %s -> %s", s.cfg, link, from, to)
	}
	b, found := reg.BindingFor(f.ID, d.ID, lt.ID)
	if !found {
		s.t.Fatalf("%s: the model has no %s %s -> %s", s.cfg, link, from, to)
	}
	return b.ParamConstraints["failover_to"]
}

// checkFailover asserts which failover group types a binding names.
func (s *shape) checkFailover(link, from, to string, want ...string) {
	s.t.Helper()
	got := s.failoverOf(link, from, to)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		s.t.Fatalf("%s: failover_to of %s %s -> %s is %v, expected %v", s.cfg, link, from, to, got, want)
	}
	s.t.Logf("SHAPE|%s|failover|%s %s->%s|%v", s.cfg, link, from, to, got)
}

// addKeyed creates an object whose only identity key is an identifier scheme (an ObjectStore is identified by its
// endpoint); the value of the key is the upper-cased name.
func (s *shape) addKeyed(typ, name, scheme string, attrs ...itAttr) {
	s.t.Helper()
	reg := s.r.reg
	ty, ok := reg.ObjectTypeByName(typ)
	sc, ok2 := reg.IdentifierSchemeByName(scheme)
	if !ok || !ok2 {
		s.t.Fatalf("%s: no type %s or scheme %s", s.cfg, typ, scheme)
	}
	up := graph.ObjectUpsert{Type: ty.ID, Name: name, Attrs: map[int]graph.Attr{},
		Key: []graph.KeyPart{{Kind: graph.PartScheme, Ref: sc.ID.String(), Value: strings.ToUpper(name)}}}
	for _, a := range attrs {
		for _, p := range reg.EffectiveProperties(ty.ID) {
			if p.Name == a.name {
				up.Attrs[p.AttrNo] = graph.Attr{Value: a.value, Grade: a.grade, Basis: model.BasisConfigured}
			}
		}
	}
	id, err := graph.NewObjectID(ty.ID, up.Key)
	if err != nil {
		s.t.Fatal(err)
	}
	s.tp.ids[name] = id
	s.tp.batch.Objects = append(s.tp.batch.Objects, up)
}
