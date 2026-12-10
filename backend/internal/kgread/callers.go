package kgread

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// What a caller may read (ADR-0194, ADR-0198): the grants of the subject become the filter of the snapshots or the grade the executor reads in.

// who is the caller as the reader judges it, and the reader that reads for it (ADR-0194, ADR-0198, ADR-0204). The reader over the query schema runs in the role
// of the highest grade the subject may read of every type; a subject whose grants cut the rows by conditions on scope keys is read for by the same reader in
// the scoped set of the schema, with the row scope the grants make. A subject whose grants cover some types only cannot be served by the query schema (it
// has no type to cut by), so it is read for by the engine of the snapshots, which cuts by the types; and for the read of the reachable set, which only the
// executor makes, such a subject is refused.
func (s *Service) who(ctx context.Context, req Request) (Reader, Who, *Problem) {
	return s.whoFor(ctx, req, false)
}

// whoFor is who; wholeOnly asks for the reader over the query schema whenever the subject can be served by it, however the caps of its grants differ: the
// reachable set is the one read that only the executor makes and gives no attribute value, so the grade it runs in changes no value it shows.
func (s *Service) whoFor(ctx context.Context, req Request, wholeOnly bool) (Reader, Who, *Problem) {
	w := Who{Account: req.Subject.ID, Agent: req.Agent}
	kg := req.KG
	if kg == "" {
		kg = graph.MainAlias
	}
	ra, p := s.seen(ctx, req.Subject, kg)
	if p != nil {
		return nil, w, p
	}
	if s.Reads != nil && (wholeOnly || s.Queries == nil || ra.Uniform()) {
		if st, ok := s.standingOf(ra); ok {
			w.Grade, w.Scope = st.Grade, st.Scope
			return s.Reads, w, nil
		}
	}
	w.Filter = s.filterOf(ra)
	if s.Queries == nil {
		return nil, w, &Problem{Code: "permission.not_in_scope", Params: map[string]any{"reason": "no_whole_read", "kg": req.KG}}
	}
	return snapshotReads{engine: s.Queries}, w, nil
}

// ReadAccess is what the subject may read in the KG, from its grants and the cap of the use (ADR-0194). A service with no grants gives every caller
// the default grant of access-control.md 5-3. The role check itself is the route's (RoleRead). A failure to read the grants is server.unavailable:
// no one reads when what they may read cannot be told.
func (s *Service) ReadAccess(ctx context.Context, subject access.Subject, kgRef string) (access.ReadAccess, *Problem) {
	if s.Grants == nil {
		return access.ReadAccess{Triples: []access.ReadTriple{{Max: access.GradeOpen}}}, nil
	}
	grants, err := s.Grants.GrantsOf(ctx, subject.ID)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("the grants of a caller cannot be read", "error", err.Error())
		}
		return access.ReadAccess{}, &Problem{Code: "server.unavailable"}
	}
	now := kernel.SystemClock{}.Now()
	if s.Now != nil {
		now = s.Now()
	}
	ra := access.StandingOf(grants, subject.Roles, now).Read(s.kgNames(ctx, kgRef)...)
	if s.Cap.Valid() {
		ra = ra.Cap(s.Cap)
	}
	return ra, nil
}

// seen is ReadAccess for a read of the KG: a KG in which the subject has no grant is answered as a KG that is not there, the same answer as for a KG
// that does not exist, so that the answer does not tell what exists beyond the scope of the subject (ADR-0213). Every read of a KG asks the grants here.
func (s *Service) seen(ctx context.Context, subject access.Subject, kgRef string) (access.ReadAccess, *Problem) {
	ra, p := s.ReadAccess(ctx, subject, kgRef)
	if p != nil {
		return ra, p
	}
	if !ra.Any() {
		return ra, NotFound("kg", kgRef)
	}
	return ra, nil
}

// GrantedIn says whether a grant of the subject holds in the KG, whatever it covers there: the runs and the events of a source are of the KG they ran
// against, and a caller whose grant is of that source (and reads no object) is in it. A grant that cannot be read says no (ADR-0194).
func (s *Service) GrantedIn(ctx context.Context, subject access.Subject, kgRef string) (bool, *Problem) {
	if s.Grants == nil {
		return true, nil
	}
	grants, err := s.Grants.GrantsOf(ctx, subject.ID)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("the grants of a caller cannot be read", "error", err.Error())
		}
		return false, &Problem{Code: "server.unavailable"}
	}
	now := kernel.SystemClock{}.Now()
	if s.Now != nil {
		now = s.Now()
	}
	return access.StandingOf(grants, subject.Roles, now).InKG(s.kgNames(ctx, kgRef)...), nil
}

// CheckKG is the answer of a read of a KG's own description (its head, its versions) to a subject that has no grant in it: a KG that is not there.
func (s *Service) CheckKG(ctx context.Context, req Request) *Problem {
	_, p := s.seen(ctx, req.Subject, req.KG)
	return p
}

// SeesKG gives, for a subject, what says whether it may see a KG, with its grants read once: the list of the KGs asks it for every KG of the list.
func (s *Service) SeesKG(ctx context.Context, subject access.Subject) (func(graph.KG) bool, *Problem) {
	sight, p := s.KGSight(ctx, subject)
	if p != nil {
		return nil, p
	}
	return func(kg graph.KG) bool { sees, _ := sight(kg); return sees }, nil
}

// KGSight gives, for a subject, what says how much of a KG it reads, with its grants read once: whether it sees the KG at all, and whether it reads it
// whole (every object of every type, so that nothing of the KG is hidden from it). What describes the KG as a whole (its change numbers, its hashes, the
// size of its copy) is for a subject that reads it whole; one that is cut by type or by row is not told how much changed out of its sight (ADR-0217).
func (s *Service) KGSight(ctx context.Context, subject access.Subject) (func(graph.KG) (sees, whole bool), *Problem) {
	if s.Grants == nil {
		return func(graph.KG) (bool, bool) { return true, true }, nil
	}
	grants, err := s.Grants.GrantsOf(ctx, subject.ID)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("the grants of a caller cannot be read", "error", err.Error())
		}
		return nil, &Problem{Code: "server.unavailable"}
	}
	now := kernel.SystemClock{}.Now()
	if s.Now != nil {
		now = s.Now()
	}
	st := access.StandingOf(grants, subject.Roles, now)
	return func(kg graph.KG) (bool, bool) {
		names := []string{kg.ID.String(), kg.Name}
		if kg.Role == graph.RoleProduction {
			names = append(names, graph.MainAlias) // the alias is a name of the production KG, which a grant may use
		}
		ra := st.Read(names...)
		return ra.Any(), ra.Whole()
	}, nil
}

// WholeKG says whether the subject reads the KG whole (see KGSight); a KG it has no grant in is a KG that is not there, as in every read.
func (s *Service) WholeKG(ctx context.Context, req Request) (bool, *Problem) {
	ra, p := s.seen(ctx, req.Subject, req.KG)
	if p != nil {
		return false, p
	}
	return ra.Whole(), nil
}

// kgNames are the names a KG goes by: what the caller wrote, and the id and the name the store knows it by.
func (s *Service) kgNames(ctx context.Context, ref string) []string {
	names := []string{ref}
	if s.KGs != nil && ref != "" {
		if kg, err := s.KGs.GetKG(ctx, ref); err == nil {
			names = append(names, kg.ID.String(), kg.Name)
		}
	}
	return names
}

// ReadFilter maps the caller to the read filter of the queries: the types its grants cover, each with the highest grade it lets through.
func (s *Service) ReadFilter(ctx context.Context, req Request) (query.ReadFilter, *Problem) {
	ra, p := s.seen(ctx, req.Subject, req.KG)
	if p != nil {
		return nil, p
	}
	return s.filterOf(ra), nil
}

// filterOf is the read filter of what a subject may read.
func (s *Service) filterOf(ra access.ReadAccess) query.ReadFilter {
	list := make([]query.Grant, 0, len(ra.Triples))
	for _, t := range ra.Triples {
		g := query.Grant{Max: model.Sensitivity(t.Max), Conditions: t.Conditions}
		for _, m := range t.Types {
			g.Types = append(g.Types, query.Selector{Kind: m.Kind, Ref: m.ID})
		}
		list = append(list, g)
	}
	return query.NewGrants(s.Registry, ra.Whole(), list...)
}

// QueryGrade is the grade a free-form or saved query runs in for the subject in the KG: the highest grade the subject may read of every type. ok
// is false when the subject reads no type whole there (a query schema has no type to cut by, so such a subject runs no query).
func (s *Service) QueryGrade(ctx context.Context, subject access.Subject, kgRef string) (model.Sensitivity, bool, *Problem) {
	ra, p := s.seen(ctx, subject, kgRef)
	if p != nil {
		return "", false, p
	}
	g, ok := ra.Grade()
	return model.Sensitivity(g), ok, nil
}

// QueryStanding is how the subject runs queries in a KG: the grade, and the row scope when its rows are cut by conditions (ADR-0204).
type QueryStanding struct {
	Grade model.Sensitivity
	// Scope is nil for a subject who reads every row of the grade.
	Scope *model.RowScope
}

// QueryStanding gives the standing of a subject for the queries of a KG. A subject with a grant that covers every object runs in its highest grade and reads
// every row. A subject whose grants all cut the rows by conditions runs in the lowest cap of its grants, which shows every row they cover and no value above
// what the grant of the row allows, and reads the rows of the row scope of its grants: the same grants make the read filter of the snapshots, so the two
// readings are one judgement (ADR-0204). ok is false for a subject whose grants cut by types alone, which a query schema cannot serve.
func (s *Service) QueryStanding(ctx context.Context, subject access.Subject, kgRef string) (QueryStanding, bool, *Problem) {
	ra, p := s.seen(ctx, subject, kgRef)
	if p != nil {
		return QueryStanding{}, false, p
	}
	st, ok := s.standingOf(ra)
	return st, ok, nil
}

// standingOf is QueryStanding of the grants read.
func (s *Service) standingOf(ra access.ReadAccess) (QueryStanding, bool) {
	if g, ok := ra.Grade(); ok {
		return QueryStanding{Grade: model.Sensitivity(g)}, true
	}
	if !ra.Conditioned() || s.Registry == nil {
		return QueryStanding{}, false
	}
	return QueryStanding{Grade: model.Sensitivity(ra.RowGrade()), Scope: rowScopeOf(s.Registry, ra)}, true
}

// VisibleObjects is the objects among ids that the subject may read in the KG as it is now: the same judgement of the type and of the scope keys that
// every read of an object makes (ADR-0213, ADR-0227). It is for the events of the objects that changed. A subject that reads the whole KG reads them
// all without a read of the KG; for any other the ids are judged one by one, and a server that has no queries judges none (fail closed).
func (s *Service) VisibleObjects(ctx context.Context, req Request, ids []graph.ObjectID) ([]graph.ObjectID, *Problem) {
	filter, p := s.ReadFilter(ctx, req)
	if p != nil {
		return nil, p
	}
	if filter.Exact() && filter.Floor() == model.SensitivityConfidential {
		return ids, nil
	}
	if s.Queries == nil {
		return nil, nil
	}
	got, err := s.Queries.Visible(ctx, req.KG, filter, ids)
	if err != nil {
		return nil, s.Refuse(req, err)
	}
	return got, nil
}
