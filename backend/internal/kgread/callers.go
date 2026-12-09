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
	w := Who{Account: req.Subject.ID, Agent: req.Agent}
	if s.Reads != nil {
		kg := req.KG
		if kg == "" {
			kg = graph.MainAlias
		}
		st, ok, p := s.QueryStanding(ctx, req.Subject, kg)
		if p != nil {
			return nil, w, p
		}
		if ok {
			w.Grade, w.Scope = st.Grade, st.Scope
			return s.Reads, w, nil
		}
	}
	rf, p := s.ReadFilter(ctx, req)
	if p != nil {
		return nil, w, p
	}
	w.Filter = rf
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
	ra, p := s.ReadAccess(ctx, req.Subject, req.KG)
	if p != nil {
		return nil, p
	}
	list := make([]query.Grant, 0, len(ra.Triples))
	for _, t := range ra.Triples {
		g := query.Grant{Max: model.Sensitivity(t.Max), Conditions: t.Conditions}
		for _, m := range t.Types {
			g.Types = append(g.Types, query.Selector{Kind: m.Kind, Ref: m.ID})
		}
		list = append(list, g)
	}
	return query.NewGrants(s.Registry, ra.Whole(), list...), nil
}

// QueryGrade is the grade a free-form or saved query runs in for the subject in the KG: the highest grade the subject may read of every type. ok
// is false when the subject reads no type whole there (a query schema has no type to cut by, so such a subject runs no query).
func (s *Service) QueryGrade(ctx context.Context, subject access.Subject, kgRef string) (model.Sensitivity, bool, *Problem) {
	ra, p := s.ReadAccess(ctx, subject, kgRef)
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
	ra, p := s.ReadAccess(ctx, subject, kgRef)
	if p != nil {
		return QueryStanding{}, false, p
	}
	if g, ok := ra.Grade(); ok {
		return QueryStanding{Grade: model.Sensitivity(g)}, true, nil
	}
	if !ra.Conditioned() || s.Registry == nil {
		return QueryStanding{}, false, nil
	}
	rules := make([]model.ScopeRule, 0, len(ra.Triples))
	for _, t := range ra.Triples {
		r := model.ScopeRule{Conditions: t.Conditions}
		for _, m := range t.Types {
			r.Types = append(r.Types, model.ScopeSelector{Kind: m.Kind, Ref: m.ID})
		}
		rules = append(rules, r)
	}
	return QueryStanding{Grade: model.Sensitivity(ra.RowGrade()), Scope: model.NewRowScope(s.Registry, rules)}, true, nil
}
