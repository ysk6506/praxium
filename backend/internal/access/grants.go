package access

import (
	"context"
	"regexp"
	"slices"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Grants (ADR-0194): one grant is a subject, a role, a scope and a cap on the sensitivity grade. Everything that needs a scope or a grade asks
// the same pure value (Standing), so the answer for one person is the same on every path.

// Grade is a sensitivity grade as a grant caps it. It has the three values of the model and is kept here as text because this unit knows no model.
type Grade string

// The grades, the lowest first.
const (
	GradeOpen         Grade = "open"
	GradeRestricted   Grade = "restricted"
	GradeConfidential Grade = "confidential"
)

// Rank orders the grades: open < restricted < confidential. A word that is no grade ranks as open, the lowest.
func (g Grade) Rank() int {
	switch g {
	case GradeConfidential:
		return 2
	case GradeRestricted:
		return 1
	}
	return 0
}

// Valid says whether g is one of the three grades.
func (g Grade) Valid() bool { return g == GradeOpen || g == GradeRestricted || g == GradeConfidential }

// HigherGrade is the higher of two grades.
func HigherGrade(a, b Grade) Grade {
	if !a.Valid() || b.Rank() > a.Rank() {
		return b
	}
	return a
}

// LowerGrade is the lower of two grades.
func LowerGrade(a, b Grade) Grade {
	if !a.Valid() || b.Rank() < a.Rank() {
		return b
	}
	return a
}

// The kinds of member of a scope: what a definition item belongs to (access-control.md 9-1) or which object types a read covers.
const (
	MemberSource  = "source"
	MemberType    = "type"
	MemberLayer   = "layer"
	MemberMapping = "mapping"
)

// Member is one thing a scope covers: a kind and the id of it.
type Member struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// Scope is where a grant holds. KGs and Members are both empty for the whole deployment. KGs narrows the read to those KGs (the other abilities
// do not look at KGs). Members narrows to the items that belong to those sources, types, layers and mappings.
type Scope struct {
	KGs     []string `json:"kgs,omitempty"`
	Members []Member `json:"members,omitempty"`
	// Conditions narrow the read to the objects whose scope keys have one of the values given (ADR-0204): the name of a property that a type declares
	// as a scope key, and the values allowed for it. Every condition must hold (and), and any one of the values of a condition is enough (or). They
	// are for reads only.
	Conditions map[string][]string `json:"object_conditions,omitempty"`
}

// Whole says whether the scope is the whole deployment.
func (s Scope) Whole() bool { return len(s.KGs) == 0 && len(s.Members) == 0 && len(s.Conditions) == 0 }

// Delegate is the field of the delegation inside the scope of a grant (REQ-235): the roles the holder may grant and revoke. It is kept and
// shown, and has no effect until the closed beta.
type Delegate struct {
	GrantableRoles []Role `json:"grantable_roles"`
}

// Grant is one grant. It is never deleted: a revoked one stays, and counts (see Standing).
type Grant struct {
	ID          string
	SubjectID   string
	SubjectKind SubjectKind
	Role        Role
	Scope       Scope
	MaxGrade    Grade
	Reason      string
	GrantedBy   string
	GrantedAt   time.Time
	// ExpiresAt is the zero time for a grant that does not expire.
	ExpiresAt time.Time
	RevokedAt time.Time
	RevokedBy string
	Delegate  *Delegate
}

// The states of a grant.
const (
	GrantActive  = "active"
	GrantRevoked = "revoked"
	GrantExpired = "expired"
)

// State says what the grant is at a moment.
func (g Grant) State(now time.Time) string {
	switch {
	case !g.RevokedAt.IsZero():
		return GrantRevoked
	case !g.ExpiresAt.IsZero() && !now.Before(g.ExpiresAt):
		return GrantExpired
	}
	return GrantActive
}

// Active says whether the grant holds at a moment.
func (g Grant) Active(now time.Time) bool { return g.State(now) == GrantActive }

// GrantRequest asks for a new grant.
type GrantRequest struct {
	SubjectID string
	Role      Role
	Scope     Scope
	// MaxGrade is open when empty.
	MaxGrade  Grade
	Reason    string
	ExpiresAt time.Time
	Delegate  *Delegate
}

// CountNamingCondition says how many of the grants hold at now and name one of the properties as an object condition (Scope.Conditions). A grant that names
// two of them is counted once. The risk grade of a change of a scope key tells this number (ADR-0232).
func CountNamingCondition(grants []Grant, now time.Time, properties []string) int {
	n := 0
	for _, g := range grants {
		if !g.Active(now) {
			continue
		}
		for _, p := range properties {
			if _, ok := g.Scope.Conditions[p]; ok {
				n++
				break
			}
		}
	}
	return n
}

// GrantBook is the port that answers which grants a subject has: every record of the subject, the revoked and the expired too, because a
// role that was ever put under grants stays under them (ADR-0194 3, 4).
type GrantBook interface {
	GrantsOf(ctx context.Context, subjectID string) ([]Grant, error)
}

// GrantStore is the management port of the grants: the routes call it and the identity unit implements it. An error carries a kernel code:
// invalid_value for a request that breaks a rule, not_found, conflict for a state that does not allow it.
type GrantStore interface {
	GrantBook
	CreateGrant(ctx context.Context, actor Subject, req GrantRequest) (Grant, error)
	RevokeGrant(ctx context.Context, actor Subject, id string) (Grant, error)
	GetGrant(ctx context.Context, id string) (Grant, error)
	// ListGrants lists the grants of one subject, or all of them when subjectID is empty, in the order of the ids.
	ListGrants(ctx context.Context, subjectID string) ([]Grant, error)
}

var (
	memberID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
	kgName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// normalScope sorts a scope and drops what is said twice, so two requests that mean one scope are one.
func normalScope(s Scope) Scope {
	kgs := slices.Clone(s.KGs)
	slices.Sort(kgs)
	kgs = slices.Compact(kgs)
	members := slices.Clone(s.Members)
	slices.SortFunc(members, func(a, b Member) int {
		if a.Kind != b.Kind {
			if a.Kind < b.Kind {
				return -1
			}
			return 1
		}
		switch {
		case a.ID < b.ID:
			return -1
		case a.ID > b.ID:
			return 1
		}
		return 0
	})
	members = slices.Compact(members)
	if len(kgs) == 0 {
		kgs = nil
	}
	if len(members) == 0 {
		members = nil
	}
	var conds map[string][]string
	for key, values := range s.Conditions {
		if conds == nil {
			conds = map[string][]string{}
		}
		v := slices.Clone(values)
		slices.Sort(v)
		conds[key] = slices.Compact(v)
	}
	return Scope{KGs: kgs, Members: members, Conditions: conds}
}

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

// GrantAuthorizer is the Authorizer of the role table with the scope of the grants: an ability whose target names a source, a type or a mapping is
// allowed only when the subject's grants cover it. A target with no id, or of another kind, is judged by the role alone, as before.
type GrantAuthorizer struct {
	Base Authorizer
	Book GrantBook
	Now  func() time.Time
}

var _ Authorizer = GrantAuthorizer{}

// memberOf is the member a target names, if it names one.
func memberOf(t Target) (Member, bool) {
	if t.ID == "" {
		return Member{}, false
	}
	switch t.Kind {
	case MemberSource, MemberType, MemberMapping:
		return Member{Kind: t.Kind, ID: t.ID}, true
	case "object-type":
		return Member{Kind: MemberType, ID: t.ID}, true
	}
	return Member{}, false
}

// Decide judges by the role, then by the scope.
func (a GrantAuthorizer) Decide(s Subject, ab Ability, t Target) Decision {
	d := a.Base.Decide(s, ab, t)
	m, scoped := memberOf(t)
	if !d.Allowed || !scoped || a.Book == nil {
		return d
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	grants, err := a.Book.GrantsOf(ctx, s.ID)
	if err != nil {
		return Decision{ReasonCode: ReasonDegraded}
	}
	now := kernel.SystemClock{}.Now()
	if a.Now != nil {
		now = a.Now()
	}
	if StandingOf(grants, s.Roles, now).Covers(RolesFor(ab), m) {
		return d
	}
	return Decision{ReasonCode: ReasonForbiddenScope}
}
