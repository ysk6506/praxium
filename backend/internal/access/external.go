package access

import "context"

// The sign-in of a person through an identity provider outside the product (ADR-0221). The provider says who the person is and which
// groups they are in; the product keeps one record of a person for it (so grants, limits and the audit record are per person) and
// derives the roles and the grants of the record from the groups, by rules the operator wrote.

// Entitlement is one thing a rule of the operator gives to the people of a group: a role, and where it holds. A rule with no KGs and no
// grade is the role on the whole deployment at the open grade. Key names the rule (its content), the same from one sign-in to the next, so
// the grant that stands for it can be found again and taken back when the person leaves the group.
type Entitlement struct {
	Role     Role
	KGs      []string
	MaxGrade Grade
	Key      string
}

// ExternalLogin is a person the identity provider vouches for, with what the rules give them. Issuer and Subject are the identity: the
// pair never names two people. Username and DisplayName are only for reading.
type ExternalLogin struct {
	Issuer       string
	Subject      string
	Username     string
	DisplayName  string
	Entitlements []Entitlement
}

// ExternalDirectory is the port that turns a person of an identity provider into a subject of the product. It keeps the record of the person,
// makes it on the first sign-in that gives at least one role, brings its roles and its managed grants in line with the entitlements at every
// sign-in, and refuses a person who has been disabled (the error carries CodeSubjectDisabled). A person that the rules give nothing is a
// subject without roles and with no record: it is signed in, and can do nothing.
type ExternalDirectory interface {
	SignInExternal(ctx context.Context, in ExternalLogin) (Subject, error)
}
