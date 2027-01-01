package kgread

import (
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The identity keys a merge kept of the object it took in (ADR-0266 decision 10).

// openKeys are the keys a caller is told: a key of a property that is not open any more is left out, though only an open property may be a key (ADR-0113).
func (s *Service) openKeys(keys []graph.IdentityKeyValue) []graph.IdentityKeyValue {
	return slices.DeleteFunc(slices.Clone(keys), func(k graph.IdentityKeyValue) bool { return !s.openKey(k.Scheme) })
}

// openKey says that the kind of key is an identifier scheme or properties of the model that are all open.
func (s *Service) openKey(name string) bool {
	if strings.HasPrefix(name, "is.") {
		return true
	}
	for _, part := range strings.Split(name, "+") {
		id, err := kernel.ParseID[model.PropertyKind](part)
		if err != nil {
			return false
		}
		ref, ok := s.Registry.Property(id)
		if !ok || ref.Property.EffectiveSensitivity() != model.SensitivityOpen {
			return false
		}
	}
	return true
}

// withAbsorbedKeys adds to the keys of the row of a revert the strong keys the merge kept of the absorbed object, when none was read of it: it is not there any more.
func (s *Service) withAbsorbedKeys(keys []duplicates.ExceptionKey, typeID model.ObjectTypeID, ev graph.IdentityEvent) []duplicates.ExceptionKey {
	gone := ev.Retired.String()
	j, ok := s.Registry.IdentityJudgeOf(typeID)
	if !ok || slices.ContainsFunc(keys, func(k duplicates.ExceptionKey) bool { return k.Object == gone }) {
		return keys
	}
	for _, k := range s.openKeys(ev.Keys) {
		if j.Strong[k.Scheme] {
			keys = append(keys, duplicates.ExceptionKey{Object: gone, Scheme: k.Scheme, Value: k.Value})
		}
	}
	return keys
}
