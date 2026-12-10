package observe

import (
	"strings"

	"github.com/ysk6506/praxium/backend/internal/lineage"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Scope is what a caller may see of the observability: the one place where it is judged (ADR-0203 decision 8). The health, the quality, the series of the
// metrics and the hints on the answers all ask it, so that what a caller reads of them is what the grants let it read of the KG: the types its grants cover
// and the sensitivity they allow. core.kgread builds it from the read filter it gives the reads of the KG; when a grant can cut the rows of a type
// (the grants by object condition), the way it is built changes there and nothing here does.
type Scope struct {
	whole  bool
	exact  bool
	reg    *model.Registry
	decide func(typeName string) (visible bool, cap model.Sensitivity)
	// rows is set when the grants cut the rows of some type by object conditions (WithRows); typeWhole says for a type whether every object of it is read.
	rows      bool
	typeWhole func(typeName string) bool
}

// WholeScope is the scope of a caller that reads every type at every sensitivity.
func WholeScope() Scope { return Scope{whole: true, exact: true} }

// NewScope makes the scope of a caller from what it may read of each type: decide says, for the name of a type, whether any grant covers it and the highest
// sensitivity the grants let through. whole is true when a grant covers every type; exact says that a count of what is hidden may be given.
func NewScope(reg *model.Registry, whole, exact bool, decide func(typeName string) (bool, model.Sensitivity)) Scope {
	return Scope{whole: whole, exact: exact, reg: reg, decide: decide}
}

// Whole says that nothing is hidden by type.
func (s Scope) Whole() bool { return s.whole }

// Exact says that the number of what is hidden may be told.
func (s Scope) Exact() bool { return s.exact }

func rank(x model.Sensitivity) int {
	switch x {
	case model.SensitivityConfidential:
		return 2
	case model.SensitivityRestricted:
		return 1
	}
	return 0
}

// SeesType says whether the caller reads the object type.
func (s Scope) SeesType(name string) bool {
	if s.whole {
		return true
	}
	if s.decide == nil {
		return false
	}
	ok, _ := s.decide(name)
	return ok
}

// SeesAttribute says whether the caller reads the attribute of the type: it reads the type and the attribute is not above its sensitivity.
func (s Scope) SeesAttribute(typeName, attr string) bool {
	if s.whole {
		return true
	}
	if s.decide == nil || s.reg == nil {
		return false
	}
	ok, cap := s.decide(typeName)
	if !ok {
		return false
	}
	t, found := s.reg.ObjectTypeByName(typeName)
	if !found {
		return false
	}
	for _, p := range s.reg.EffectiveProperties(t.ID) {
		if p.Name == attr {
			return rank(p.EffectiveSensitivity()) <= rank(cap)
		}
	}
	return false
}

// Visible says whether the caller sees the resource. A type or an attribute is seen when it is read. A link type, the KG and a number about all of it are seen
// by a caller that reads everything. What a type is made of (a source, a dataset, a feed) is seen when a type made of it is read: the caller may know that the
// types it reads are late and which source they wait for, and no more.
func (s Scope) Visible(kind, id string, g *lineage.Graph) bool {
	if s.whole {
		return true
	}
	switch kind {
	case ResObjectType:
		return s.SeesType(id)
	case ResAttribute:
		typ, attr, _ := strings.Cut(id, ".")
		return s.SeesAttribute(typ, attr)
	case ResSource, ResDataset, ResFeed, ResPipeline:
		if g == nil {
			return false
		}
		start := NodeID(kind, id)
		if kind == ResPipeline {
			start = NodeID(ResSource, id)
		}
		for _, d := range g.Reach(start, lineage.Down) {
			if n, _ := g.Node(d); n.Kind == lineage.NodeObjectType && s.SeesType(n.Name) {
				return true
			}
		}
	}
	return false
}
