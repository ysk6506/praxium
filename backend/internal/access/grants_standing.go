package access

import (
	"slices"
	"time"
)

// Standing is what the grants of one subject say at a moment, for the roles the subject holds. It is a value: it reads no store and has no clock.
type Standing struct {
	roles  []Role
	grants []Grant
	now    time.Time
}

// StandingOf puts the grants of a subject (all its records) with the roles it holds and a moment.
func StandingOf(grants []Grant, roles []Role, now time.Time) Standing {
	return Standing{roles: slices.Clone(roles), grants: slices.Clone(grants), now: now}
}

// under says whether the role was ever put under grants: any record of it, whatever its state.
func (st Standing) under(r Role) bool {
	for _, g := range st.grants {
		if g.Role == r {
			return true
		}
	}
	return false
}

func (st Standing) active(r Role) []Grant {
	var out []Grant
	for _, g := range st.grants {
		if g.Role == r && g.Active(st.now) {
			out = append(out, g)
		}
	}
	return out
}

// ReadTriple is what one grant gives to a read: the object types it covers (nil is every type) and the highest grade it lets through.
type ReadTriple struct {
	Types []Member
	// Conditions are the object conditions of the grant (Scope.Conditions): the read covers the objects whose scope keys fit them.
	Conditions map[string][]string
	Max        Grade
}

// Unrestricted says that the triple covers every object of every type.
func (t ReadTriple) Unrestricted() bool { return t.Types == nil && len(t.Conditions) == 0 }

// ReadAccess is what the subject may read in one KG: the union of the triples. No triple means nothing is readable.
type ReadAccess struct {
	Triples []ReadTriple
}

// Whole says whether some triple covers every object of every type, so nothing is hidden by type or by the value of a scope key.
func (a ReadAccess) Whole() bool {
	for _, t := range a.Triples {
		if t.Unrestricted() {
			return true
		}
	}
	return false
}

// Any says whether the subject may read something of the KG: some triple holds. No triple is a KG the subject has no grant in, which a read answers as
// a KG that is not there (the grants say nothing of what is not theirs). It is the one question that every read of a KG asks first.
func (a ReadAccess) Any() bool { return len(a.Triples) > 0 }

// Uniform says that one grade is the grade of every object the subject reads: a subject who reads some grant whole has no triple of some types or
// rows that lets through more than the grants of the whole do, and a subject whose rows are cut by conditions has the same cap in every triple. The reads
// of a query schema run in one grade (Grade, RowGrade); a subject who is not uniform is read for object by object, by the highest cap of the triples that
// cover the object, so that the grade of an object is the one judgement on every path (ADR-0213).
func (a ReadAccess) Uniform() bool {
	whole, ok := a.Grade()
	for _, t := range a.Triples {
		if ok && t.Max.Rank() > whole.Rank() || !ok && t.Max.Rank() != a.Triples[0].Max.Rank() {
			return false
		}
	}
	return true
}

// Conditioned says whether some triple has object conditions: then the rows a caller may read are cut by the values of scope keys.
func (a ReadAccess) Conditioned() bool {
	for _, t := range a.Triples {
		if len(t.Conditions) > 0 {
			return true
		}
	}
	return false
}

// Grade is the highest grade the subject may read of every object in the KG, and false when no triple covers every object. It is the grade a query
// runs in when nothing is cut by rows: a query schema is made of a grade and a KG, and has no type to cut by.
func (a ReadAccess) Grade() (Grade, bool) {
	var best Grade
	found := false
	for _, t := range a.Triples {
		if t.Unrestricted() {
			best, found = HigherGrade(best, t.Max), true
		}
	}
	return best, found
}

// RowGrade is the grade a query runs in for a subject whose rows are cut by conditions (ADR-0204): the lowest cap among its triples. A query has one
// grade for every row it reads, so the grade that shows every row the triples cover without showing a row above what the triple of the row allows is
// the lowest of the caps. It is the lowest grade when there is no triple.
func (a ReadAccess) RowGrade() Grade {
	low := GradeConfidential
	for _, t := range a.Triples {
		low = LowerGrade(low, t.Max)
	}
	if len(a.Triples) == 0 {
		return GradeOpen
	}
	return low
}

// Cap lowers every triple to at most the grade (the cap of a channel).
func (a ReadAccess) Cap(max Grade) ReadAccess {
	out := ReadAccess{Triples: make([]ReadTriple, len(a.Triples))}
	for i, t := range a.Triples {
		out.Triples[i] = ReadTriple{Types: t.Types, Conditions: t.Conditions, Max: LowerGrade(t.Max, max)}
	}
	return out
}

// Read says what the subject may read in the KG, which is known by the names it goes by (its id, its name). A role of the subject that has no
// grant record reads everything, at open, as it does without grants (ADR-0194 4); a role that has records reads what its active grants cover.
func (st Standing) Read(kgNames ...string) ReadAccess {
	var out ReadAccess
	for _, r := range st.roles {
		if !r.IncludesRead() {
			continue
		}
		if !st.under(r) {
			out.Triples = append(out.Triples, ReadTriple{Max: GradeOpen})
			continue
		}
		for _, g := range st.active(r) {
			if len(g.Scope.KGs) > 0 && !anyIn(g.Scope.KGs, kgNames) {
				continue
			}
			if t, ok := readOf(g); ok {
				out.Triples = append(out.Triples, t)
			}
		}
	}
	return out
}

// InKG says whether some grant of the subject holds in the KG, whatever it covers there: a grant of sources only reads no object (Read has no triple for it)
// and is in the KG all the same, as the runs of its sources are of that KG. A role with no grant record holds everywhere, as it does for Read.
func (st Standing) InKG(kgNames ...string) bool {
	for _, r := range st.roles {
		if !r.IncludesRead() {
			continue
		}
		if !st.under(r) {
			return true
		}
		for _, g := range st.active(r) {
			if len(g.Scope.KGs) == 0 || anyIn(g.Scope.KGs, kgNames) {
				return true
			}
		}
	}
	return false
}

// readOf is what one active grant lets its holder read: the whole KG, or the types and layers of its members.
func readOf(g Grant) (ReadTriple, bool) {
	grade := g.MaxGrade
	if !grade.Valid() {
		grade = GradeOpen
	}
	if len(g.Scope.Members) == 0 {
		return ReadTriple{Conditions: g.Scope.Conditions, Max: grade}, true
	}
	var types []Member
	for _, m := range g.Scope.Members {
		if m.Kind == MemberType || m.Kind == MemberLayer {
			types = append(types, m)
		}
	}
	// members that are only sources and mappings cover no object: a source is not an object read (access-control.md 5-1)
	if len(types) == 0 {
		return ReadTriple{}, false
	}
	return ReadTriple{Types: types, Conditions: g.Scope.Conditions, Max: grade}, true
}

func anyIn(list, names []string) bool {
	for _, n := range names {
		if n != "" && slices.Contains(list, n) {
			return true
		}
	}
	return false
}

// ApproverScopes are the scopes the subject approves in, for the kinds a definition item belongs to. whole is true when the approver role has no
// grant record or an active grant of it is whole; then the list is empty and means everything. Otherwise the list is what the active grants
// name, and may be empty: an approver whose grants have all been revoked approves nothing.
func (st Standing) ApproverScopes() (scopes []Member, whole bool) {
	if !slices.Contains(st.roles, RoleApprover) {
		return nil, false
	}
	if !st.under(RoleApprover) {
		return nil, true
	}
	scopes = []Member{}
	for _, g := range st.active(RoleApprover) {
		if len(g.Scope.Members) == 0 {
			return nil, true
		}
		for _, m := range g.Scope.Members {
			if (m.Kind == MemberSource || m.Kind == MemberType || m.Kind == MemberMapping) && !slices.Contains(scopes, m) {
				scopes = append(scopes, m)
			}
		}
	}
	return scopes, false
}

// Covers says whether one of the roles (the roles that hold an ability) that the subject holds covers a member: a role with no grant record
// covers everything, and a role with records covers what an active grant names (a grant with no members covers every member).
func (st Standing) Covers(roles []Role, m Member) bool {
	for _, r := range roles {
		if !slices.Contains(st.roles, r) {
			continue
		}
		if !st.under(r) {
			return true
		}
		for _, g := range st.active(r) {
			if len(g.Scope.Members) == 0 || slices.Contains(g.Scope.Members, m) {
				return true
			}
		}
	}
	return false
}
