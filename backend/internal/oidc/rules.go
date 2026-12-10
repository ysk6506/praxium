package oidc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// MaxRules is how many rules a file may hold, and MaxGroupLength how long the name of a group in a rule may be.
const (
	MaxRules       = 256
	MaxGroupLength = 256
)

// Rule gives the people of one group of the provider a role, and says where it holds: on the KGs it names (all of them when it names none),
// up to a grade (open when it names none). Several rules may name the same group, and a person in several groups gets all of them.
type Rule struct {
	Group    string   `json:"group"`
	Role     string   `json:"role"`
	KGs      []string `json:"kgs,omitempty"`
	MaxGrade string   `json:"max_grade,omitempty"`
}

// Rules is the content of the file of rules.
type Rules struct {
	Rules []Rule `json:"rules"`

	entitlements []entitlementOf
}

type entitlementOf struct {
	group string
	e     access.Entitlement
}

// ParseRules reads the file of rules and checks every rule as a grant is checked: the role has to be one of a person, the KGs and the grade
// well formed. Unknown fields are an error, so a misspelt field does not quietly give more than it was meant to.
func ParseRules(data []byte) (*Rules, error) {
	var r Rules
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, kernel.Wrap(kernel.CodeInvalidValue, err, `the rules are not {"rules": [{"group": "...", "role": "...", "kgs": [...], "max_grade": "..."}]}`)
	}
	if dec.More() {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the rules file holds more than one JSON value")
	}
	if len(r.Rules) > MaxRules {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the rules file holds more than %d rules", MaxRules)
	}
	for i, rule := range r.Rules {
		e, err := rule.entitlement()
		if err != nil {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "rule %d (group %q): %s", i+1, rule.Group, err.Error())
		}
		r.entitlements = append(r.entitlements, entitlementOf{group: rule.Group, e: e})
	}
	return &r, nil
}

func (r Rule) entitlement() (access.Entitlement, error) {
	if r.Group == "" || len(r.Group) > MaxGroupLength {
		return access.Entitlement{}, kernel.Errorf(kernel.CodeInvalidValue, "group is a name of at most %d characters", MaxGroupLength)
	}
	for _, c := range r.Group {
		if unicode.IsControl(c) {
			return access.Entitlement{}, kernel.Errorf(kernel.CodeInvalidValue, "group holds a control character")
		}
	}
	role, ok := access.ParseRole(r.Role)
	if !ok {
		return access.Entitlement{}, kernel.Errorf(kernel.CodeInvalidValue, "role %q is not one of the eight roles", r.Role)
	}
	// the same checks as a grant of a person: a role of a service account, a KG name that is no name, a grade that is none
	checked, err := access.CheckGrantRequest(access.SubjectPerson, access.GrantRequest{Role: role, Scope: access.Scope{KGs: r.KGs}, MaxGrade: access.Grade(r.MaxGrade)}, time.Time{})
	if err != nil {
		return access.Entitlement{}, err
	}
	sum := sha256.Sum256([]byte(r.Group + "\x00" + string(role) + "\x00" + strings.Join(checked.Scope.KGs, ",") + "\x00" + string(checked.MaxGrade)))
	return access.Entitlement{Role: role, KGs: checked.Scope.KGs, MaxGrade: checked.MaxGrade, Key: hex.EncodeToString(sum[:6])}, nil
}

// Entitlements are what the rules give to a person in these groups, in the order of the rules and each once.
func (r *Rules) Entitlements(groups []string) []access.Entitlement {
	if r == nil {
		return nil
	}
	var out []access.Entitlement
	seen := map[string]bool{}
	for _, rule := range r.entitlements {
		if !slices.Contains(groups, rule.group) || seen[rule.e.Key] {
			continue
		}
		seen[rule.e.Key] = true
		out = append(out, rule.e)
	}
	return out
}
