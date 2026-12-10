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
