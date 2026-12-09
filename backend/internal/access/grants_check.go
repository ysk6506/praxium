package access

import (
	"regexp"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The limits of one grant.
const (
	MaxMembers = 64
	MaxKGs     = 16
	MaxReason  = 256
	// MaxConditionKeys, MaxConditionValues and MaxConditionValueLength bound the object conditions of one grant (ADR-0204): a type has at most four
	// scope keys, and a value is a short text.
	MaxConditionKeys        = 4
	MaxConditionValues      = 256
	MaxConditionValueLength = 128
)

// conditionKey is the name of a property that a type may declare as a scope key: the name of an organisation property (org. and snake_case) or of a
// standard one.
var conditionKey = regexp.MustCompile(`^[a-z][a-z0-9_.]{0,63}$`)

// CheckGrantRequest says whether a request breaks a rule of the shape of a grant. Whether the subject exists and holds the role is for the
// service, which knows the subject.
func CheckGrantRequest(kind SubjectKind, req GrantRequest, now time.Time) (GrantRequest, error) {
	if !req.Role.Valid() {
		return GrantRequest{}, badGrant("%q is not a role", string(req.Role))
	}
	if req.MaxGrade == "" {
		req.MaxGrade = GradeOpen
	}
	if err := checkGrantText(req, now); err != nil {
		return GrantRequest{}, err
	}
	if err := checkGrantScope(req.Scope); err != nil {
		return GrantRequest{}, err
	}
	req.Scope = normalScope(req.Scope)
	if err := checkRoleShape(kind, req); err != nil {
		return GrantRequest{}, err
	}
	if err := checkDelegate(req.Delegate); err != nil {
		return GrantRequest{}, err
	}
	return req, nil
}

func badGrant(format string, args ...any) error {
	return kernel.Errorf(kernel.CodeInvalidValue, format, args...)
}

// checkGrantText holds the rules of the grade, the reason and the end of a grant.
func checkGrantText(req GrantRequest, now time.Time) error {
	if !req.MaxGrade.Valid() {
		return badGrant("max_grade is open, restricted or confidential")
	}
	if utf8.RuneCountInString(req.Reason) > MaxReason {
		return badGrant("the reason is longer than %d characters", MaxReason)
	}
	for _, r := range req.Reason {
		if unicode.IsControl(r) {
			return badGrant("the reason holds a control character")
		}
	}
	if !req.ExpiresAt.IsZero() && !req.ExpiresAt.After(now) {
		return badGrant("expires_at is not in the future")
	}
	return nil
}

// checkGrantScope holds the rules of the size and the names of a scope.
func checkGrantScope(sc Scope) error {
	if len(sc.KGs) > MaxKGs || len(sc.Members) > MaxMembers {
		return badGrant("a scope names at most %d KGs and %d members", MaxKGs, MaxMembers)
	}
	for _, k := range sc.KGs {
		if !kgName.MatchString(k) {
			return badGrant("%q is not the name or the id of a KG", k)
		}
	}
	for _, m := range sc.Members {
		if !slices.Contains([]string{MemberSource, MemberType, MemberLayer, MemberMapping}, m.Kind) || !memberID.MatchString(m.ID) {
			return badGrant("a member of a scope is a source, a type, a layer or a mapping with its id")
		}
	}
	return checkConditions(sc.Conditions)
}

// checkConditions holds the rules of the object conditions: how many keys and values there are and what they look like. Whether a key is a scope key of
// a type of the model is for the reader of the grant: the model may change after the grant was made, and a condition on a key that no type has covers nothing.
func checkConditions(conds map[string][]string) error {
	if len(conds) > MaxConditionKeys {
		return badGrant("object_conditions has at most %d keys", MaxConditionKeys)
	}
	for key, values := range conds {
		if !conditionKey.MatchString(key) {
			return badGrant("%q is not the name of a property", key)
		}
		if len(values) == 0 || len(values) > MaxConditionValues {
			return badGrant("object_conditions.%s takes one to %d values", key, MaxConditionValues)
		}
		for _, v := range values {
			if v == "" || utf8.RuneCountInString(v) > MaxConditionValueLength {
				return badGrant("a value of object_conditions.%s is empty or longer than %d characters", key, MaxConditionValueLength)
			}
			for _, r := range v {
				if unicode.IsControl(r) {
					return badGrant("a value of object_conditions.%s holds a control character", key)
				}
			}
		}
	}
	return nil
}

// checkDelegate holds the rules of the right to grant on.
func checkDelegate(d *Delegate) error {
	if d == nil {
		return nil
	}
	if len(d.GrantableRoles) == 0 {
		return badGrant("delegate names the roles it may grant")
	}
	for _, r := range d.GrantableRoles {
		if r != RoleViewer && r != RoleEditor {
			return badGrant("delegate may grant only viewer and editor")
		}
	}
	return nil
}

// checkRoleShape holds the rules that depend on the role: the admin and the auditor are whole, the ingester pushes to sources and reads nothing.
func checkRoleShape(kind SubjectKind, req GrantRequest) error {
	bad := func(format string, args ...any) error { return kernel.Errorf(kernel.CodeInvalidValue, format, args...) }
	switch req.Role {
	case RoleAdmin, RoleAuditor:
		if len(req.Scope.Members) > 0 || len(req.Scope.Conditions) > 0 {
			return bad("the scope of the %s is always whole: only kgs and max_grade can narrow what it reads", string(req.Role))
		}
	case RoleIngester:
		if len(req.Scope.Conditions) > 0 {
			return bad("an ingester reads nothing: it has no object_conditions")
		}
		if kind != SubjectSystemAccount {
			return bad("only a service account takes the ingester role")
		}
		if len(req.Scope.KGs) > 0 || req.MaxGrade != GradeOpen {
			return bad("an ingester reads nothing: it has no kgs and no max_grade")
		}
		if len(req.Scope.Members) == 0 {
			return bad("an ingester grant names the sources it may push to")
		}
		for _, m := range req.Scope.Members {
			if m.Kind != MemberSource {
				return bad("an ingester grant names sources only")
			}
		}
	}
	return nil
}
