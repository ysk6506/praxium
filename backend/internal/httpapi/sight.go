package httpapi

import (
	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// What a caller sees of the sources, the runs and their numbers (ADR-0213, REQ-1232). The reads of the KG judge by the grants of the caller in the KG; the
// reads of the definitions of a source and of the runs of it (the source scope, access-control.md 5-1) judge by the grants too, and a number of a run that
// is by type (the tally of the rows a run changed) is judged by the read filter the reads of the KG use. One sight is made for a call, so that the grants
// of a list of runs are read once for each KG and each source in it.

// sight is what one call has judged of the KGs and the sources it shows.
type sight struct {
	c       *call
	kgs     map[string]kgSight
	sources map[string]bool
	// inspected is the sources whose runs the caller reads the cause of.
	inspected map[string]bool
}

// kgSight is the grants of the caller in one KG: whether a grant of it holds there (the runs of its sources are of the KG), and the read filter of what it
// reads of the KG itself, nil when it reads no object there.
type kgSight struct {
	in     bool
	filter query.ReadFilter
}

func (c *call) newSight() *sight {
	return &sight{c: c, kgs: map[string]kgSight{}, sources: map[string]bool{}, inspected: map[string]bool{}}
}

// kg is the sight of the caller in the KG named (the id or the name).
func (s *sight) kg(ref string) kgSight {
	if k, ok := s.kgs[ref]; ok {
		return k
	}
	var k kgSight
	k.in, _ = s.c.v().read.GrantedIn(s.c.r.Context(), s.c.subject, ref)
	if f, p := s.c.v().read.ReadFilter(s.c.r.Context(), kgread.Request{Subject: s.c.subject, KG: ref}); p == nil {
		k.filter = f
	}
	s.kgs[ref] = k
	return k
}

// source says whether the caller reads the definition and the runs of the source: the source scope of its grants.
func (s *sight) source(id string) bool {
	if ok, done := s.sources[id]; done {
		return ok
	}
	ok := s.c.s.authz.Decide(s.c.subject, access.AbilityReadDefinitions, access.Target{Kind: "source", ID: id}).Allowed
	s.sources[id] = ok
	return ok
}

// run says whether the caller reads the run: the source of it is in its scope and so is the KG it ran against.
func (s *sight) run(r ingestsvc.Run) bool {
	return s.source(r.Source) && (r.KG == "" || s.kg(r.KG).in)
}

// tallyShown says whether the caller reads the rows a tally is of (a caller who reads no object of the KG has no filter and reads none): objects by the read filter of their type, and links only for a caller who reads
// everything, as a link is judged by its two ends. It is the one rule of the counts of an event and of the report of a run.
func tallyShown(reg *model.Registry, filter query.ReadFilter, kind, typ string) bool {
	if filter == nil {
		return false
	}
	if filter.Exact() {
		return true
	}
	if kind != "object" {
		return false
	}
	ot, ok := reg.ObjectTypeByName(typ)
	return ok && filter.Decide(query.Target{Type: ot}).Visible
}

// inspect says whether the caller may read the words of what went wrong in the runs of a source: the ability inspect_sources for the source, the rule the
// preview of a definition keeps for the values it shows (values_shown). The role is the editor's, the operator's and the admin's, and the source scope of a grant
// holds, so an operator who has the source alone reads the cause of its runs (ADR-0238).
func (s *sight) inspect(source string) bool {
	if ok, done := s.inspected[source]; done {
		return ok
	}
	ok := s.c.s.authz.Decide(s.c.subject, access.AbilityInspectSources, access.Target{Kind: "source", ID: source}).Allowed
	s.inspected[source] = ok
	return ok
}

// shown is the run as the caller may read it: the rows by type of its report are those of the types it reads, and a safeguard that names a type it does
// not read leaves the type and its numbers out (the code and whether it stopped the run stay). The cause of its end and the lines of its datasets that could
// not be read are left out for a caller who may not inspect its source, with a mark that there are some. The run given is not changed.
func (s *sight) shown(r ingestsvc.Run) ingestsvc.Run {
	if !s.inspect(r.Source) {
		r.End.CauseHidden, r.End.Cause = r.End.Cause != "", ""
		r.Report = r.Report.WithoutSamples()
		r.Warnings = withoutWarningCauses(r.Warnings)
	}
	if r.KG == "" {
		return r
	}
	k := s.kg(r.KG)
	if k.filter != nil && k.filter.Exact() && k.filter.Floor() == model.SensitivityConfidential {
		return r
	}
	reg := s.c.v().reg
	r.Report = r.Report.WithTally(func(kind, typ string) bool { return tallyShown(reg, k.filter, kind, typ) })
	guard := make([]ingestsvc.GuardReason, len(r.Guard))
	copy(guard, r.Guard)
	for i, g := range guard {
		if g.Code == ingestsvc.GuardMassLoss && !tallyShown(reg, k.filter, "object", g.Type) {
			guard[i].Type, guard[i].Closed, guard[i].Live = "", 0, 0
		}
	}
	r.Guard = guard
	return r
}

// withoutWarningCauses is the warnings of a run for a caller who may not inspect its source: the words of each cause are left out, with a mark that there are some.
func withoutWarningCauses(in []ingestsvc.Warning) []ingestsvc.Warning {
	out := make([]ingestsvc.Warning, len(in))
	for i, w := range in {
		w.CauseHidden, w.Cause = w.Cause != "", ""
		out[i] = w
	}
	return out
}
