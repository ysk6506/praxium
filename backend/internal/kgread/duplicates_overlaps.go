package kgread

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/query"
)

// ReadableObjects says which of the objects the caller reads, and the name each has now: an object the caller may not read, one that is not in the KG any more, and one of an
// object type the caller does not read are all left out, and nothing says which of them it was. It is how what a trial shows of the KG is cut to what the caller may see
// (ADR-0242 decision 6). A KG that cannot be read gives the problem, and the caller shows none.
func (s *Service) ReadableObjects(ctx context.Context, req Request, ids []string) (map[string]string, *Problem) {
	out := map[string]string{}
	for len(ids) > 0 {
		n := min(len(ids), query.MaxBatchGet)
		res, p := s.BatchGetExact(ctx, req, query.BatchGetInput{Common: query.Common{KG: req.KG}, ObjectIDs: ids[:n], Include: []string{query.IncludeLinkCounts}})
		if p != nil {
			return nil, p
		}
		for _, it := range res.Data.Items {
			out[it.Object.ObjectID] = it.Object.DisplayName
		}
		ids = ids[n:]
	}
	return out, nil
}
