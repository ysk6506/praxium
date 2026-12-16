package model

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The values of the fields the second version of the standard model added (ADR-0243).
var (
	schemeScopes     = []string{"global", "source", "parent", "host"}
	schemeReuses     = []string{"unique", "reusable"}
	crosswalkOK      = []string{CrosswalkSame, CrosswalkNarrower, CrosswalkBroader, CrosswalkRelated}
	retentionClasses = []string{"durable", "ephemeral"}
)

// checkVersion2Fields checks the crosswalks, the retention class, the scope and reuse of an identifier scheme and the identity
// equivalence table. Every field is optional: a definition that leaves them out is as sound as it was before.
func (c *checker) checkVersion2Fields() {
	for i := range c.defs.ObjectTypes {
		t := &c.defs.ObjectTypes[i]
		what := describe("object type", t.ID)
		c.checkCrosswalk(what, t.Crosswalk)
		if t.RetentionClass != "" && !contains(retentionClasses, t.RetentionClass) {
			c.fail(CodeClosedList, "%s has the retention class %q: want durable or ephemeral", what, t.RetentionClass)
		}
	}
	for i := range c.defs.LinkTypes {
		c.checkCrosswalk(describe("link type", c.defs.LinkTypes[i].ID), c.defs.LinkTypes[i].Crosswalk)
	}
	for i := range c.defs.Schemes {
		s := &c.defs.Schemes[i]
		what := describe("identifier scheme", s.ID)
		if s.Scope != "" && !contains(schemeScopes, s.Scope) {
			c.fail(CodeClosedList, "%s has the scope %q: want global, source, parent or host", what, s.Scope)
		}
		if s.Reuse != "" && !contains(schemeReuses, s.Reuse) {
			c.fail(CodeClosedList, "%s has the reuse %q: want unique or reusable", what, s.Reuse)
		}
	}
	for _, e := range c.defs.IdentityEquivalence {
		c.checkEquivalence(e)
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (c *checker) checkCrosswalk(what string, lines []Crosswalk) {
	for _, line := range lines {
		if strings.TrimSpace(line.Standard) == "" || strings.TrimSpace(line.Item) == "" {
			c.fail(CodeRequiredField, "%s has a crosswalk line without a standard or an item", what)
		}
		if !contains(crosswalkOK, line.Relation) {
			c.fail(CodeClosedList, "%s has a crosswalk line with the relation %q: want same, narrower, broader or related", what, line.Relation)
		}
	}
}

// checkEquivalence checks that the type, the schemes and the properties an equivalence names exist. A key is an identifier scheme id
// or a property id, or several property ids joined by "+".
func (c *checker) checkEquivalence(e IdentityEquivalence) {
	what := "the identity equivalence of " + e.Type
	id, err := kernel.ParseID[ObjectTypeKind](e.Type)
	if err != nil || c.types[id] == nil {
		c.fail(CodeSchemeUnknown, "%s names an object type the model does not have", what)
		return
	}
	for _, group := range e.Same {
		if len(group) < 2 {
			c.fail(CodeSchemeUnknown, "%s has a group of fewer than two keys", what)
		}
		for _, key := range group {
			c.checkEquivalenceKey(what, key)
		}
	}
	for _, key := range e.Never {
		c.checkEquivalenceKey(what, key)
	}
	c.checkEvidence(what, e.Evidence)
}

// checkEvidence checks the signs of weak evidence of an equivalence: an id each, a weight in (0, 1] and keys the model has.
func (c *checker) checkEvidence(what string, evidence []IdentityEvidence) {
	seen := map[string]bool{}
	for _, ev := range evidence {
		if ev.ID == "" || seen[ev.ID] {
			c.fail(CodeSchemeUnknown, "%s has a sign of evidence with no id or with an id used twice", what)
		}
		seen[ev.ID] = true
		if !(ev.Weight > 0 && ev.Weight <= 1) || len(ev.Keys) == 0 {
			c.fail(CodeSchemeUnknown, "%s has the sign %q with a weight outside (0, 1] or with no key", what, ev.ID)
		}
		for _, key := range ev.Keys {
			if key != EvidenceName {
				c.checkEquivalenceKey(what, key)
			}
		}
	}
}

// checkEquivalenceKey checks one key of an equivalence: each part is an identifier scheme or a property of the model.

// checkEquivalenceKey checks one key of an equivalence: each part is an identifier scheme or a property of the model.
func (c *checker) checkEquivalenceKey(what, key string) {
	for _, part := range strings.Split(key, "+") {
		if strings.HasPrefix(part, "is.") {
			if sid, err := kernel.ParseID[IdentifierSchemeKind](part); err != nil || c.schemes[sid] == nil {
				c.fail(CodeSchemeUnknown, "%s names the identifier scheme %q, which the model does not have", what, part)
			}
			continue
		}
		if pid, err := kernel.ParseID[PropertyKind](part); err != nil || c.props[pid] == nil {
			c.fail(CodeSchemeUnknown, "%s names the property %q, which the model does not have", what, part)
		}
	}
}
