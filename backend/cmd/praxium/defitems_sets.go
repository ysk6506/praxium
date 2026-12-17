package main

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

var _ httpapi.DefinitionSetHistory = (*itemsDesk)(nil)

// Sets implements httpapi.DefinitionSetHistory: the newest sets of the definitions of the folder, as `praxium definitions history` reads them.
func (s *itemsDesk) Sets(ctx context.Context, limit int) ([]httpapi.DefinitionSetInfo, error) {
	if !definitionsExist(s.dir) {
		return nil, nil
	}
	st, err := openModelState(s.dir, true, s.d)
	if err != nil {
		return nil, err
	}
	sets, err := st.svc.History(ctx, 0, limit)
	if err != nil {
		return nil, err
	}
	out := make([]httpapi.DefinitionSetInfo, 0, len(sets))
	for _, set := range sets {
		restores, err := restoredSet(ctx, st.svc, set)
		if err != nil {
			return nil, err
		}
		out = append(out, httpapi.DefinitionSetInfo{No: set.No, Hash: set.Hash, Origin: string(set.Origin), ProposalID: set.ProposalID, CreatedBy: set.CreatedBy,
			CreatedAt: set.CreatedAt, Message: set.Message, Restores: restores})
	}
	return out, nil
}
