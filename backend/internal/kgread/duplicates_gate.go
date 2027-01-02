package kgread

import (
	"context"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The gate of the approval of a decision that merges two objects (ADR-0242 decision 4, access-control 9-1): the one who approves reads both objects. A merge puts the values
// and links of the absorbed object into the survivor, so an approver who reads one of them would let a reader of the other see more than the grants say.

// The blockers an approval of a merge is refused for.
const (
	// BlockerCannotReadBoth is an approver who does not read both objects.
	BlockerCannotReadBoth = "approver_cannot_read_both"
	// BlockerScopeWidens is the same for a type whose rows are cut by scope keys: the merged object has the scope of one of the two, so what a reader of the scope of the other sees
	// changes, and the approver has to cover both.
	BlockerScopeWidens = "scope_widens"
)

// DuplicateApprovalGate says why the caller may not approve a merge of the two objects of a type, or an empty text when it may: it reads both. A pair that cannot be read says
// so and never which of the two it could not.
func (s *Service) DuplicateApprovalGate(ctx context.Context, req Request, typeName string, pair []string) (string, *Problem) {
	if len(pair) != 2 {
		return BlockerCannotReadBoth, nil
	}
	seen, p := s.readableByWhatTheyStandFor(ctx, req, pair)
	if p != nil {
		return "", p
	}
	if seen[pair[0]] && seen[pair[1]] {
		return "", nil
	}
	if t, ok := s.Registry.ObjectTypeByName(typeName); ok && len(s.Registry.ScopeKeys(t.ID)) > 0 {
		return BlockerScopeWidens, nil
	}
	return BlockerCannotReadBoth, nil
}

// readableByWhatTheyStandFor says which of the ids the caller reads. An object that was merged into another is read as that one, as every read of an old id is
// (ADR-0266): a decision about a pair that is one now (its survivor changed, or taken back) is still one that can be approved.
func (s *Service) readableByWhatTheyStandFor(ctx context.Context, req Request, ids []string) (map[string]bool, *Problem) {
	direct, p := s.ReadableObjects(ctx, req, ids)
	if p != nil {
		return nil, p
	}
	seen, asked := map[string]bool{}, []string{}
	for _, id := range ids {
		if _, ok := direct[id]; ok {
			seen[id] = true
		} else {
			asked = append(asked, id)
		}
	}
	if len(asked) == 0 {
		return seen, nil
	}
	into := s.survivorsOf(ctx, req, query.Common{KG: req.KG}, asked)
	for _, id := range asked {
		if into[id] == "" {
			continue
		}
		survivor, p := s.ReadableObjects(ctx, req, []string{into[id]})
		if p != nil {
			return nil, p
		}
		_, seen[id] = survivor[into[id]]
	}
	return seen, nil
}

// DecisionKG says which KG a row of the exceptions is about, for a judgement that has no KG in its path (the approval of a proposal is a route of the proposal, not of a
// KG): the KG that keeps the candidate the row was drawn from (its evidence_ref). A row that names no candidate, or one no KG keeps, is about the main KG, which is the KG
// the decisions are judged on in a server that has one (ADR-0252).
func (s *Service) DecisionKG(ctx context.Context, evidenceRef string) string {
	if s.KGs == nil || s.Duplicates == nil || evidenceRef == "" {
		return graph.MainAlias
	}
	kgs, err := s.KGs.ListKGs(ctx)
	if err != nil {
		return graph.MainAlias
	}
	for _, kg := range kgs {
		if _, found, err := s.Duplicates.Get(ctx, kg.ID, evidenceRef); err == nil && found {
			return kg.ID.String()
		}
	}
	return graph.MainAlias
}

// ReadsType says whether the caller of the request may read the objects of a type in its KG: a grant that covers the type, or all of them. A caller that may not is not told the
// name of the type (a refusal of an approval says a pair cannot be read and not of what type), and a KG the caller has no grant in reads nothing.
func (s *Service) ReadsType(ctx context.Context, req Request, typeName string) bool {
	ra, p := s.ReadAccess(ctx, req.Subject, req.KG)
	if p != nil || !ra.Any() {
		return false
	}
	t, ok := s.Registry.ObjectTypeByName(typeName)
	if !ok {
		return false
	}
	for _, tr := range ra.Triples {
		if tr.Types == nil || slices.ContainsFunc(tr.Types, func(m access.Member) bool { return m.ID == t.ID.String() || m.ID == typeName }) {
			return true
		}
	}
	return false
}
