package kgread

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// BatchGet asks for many objects at once with the typed input (REQ-1306): the objects the caller may read, each as get gives it, from one state of the KG. The objects
// it gives count into the objects the account may read in an hour, as those of get do. The old id of an object that was merged into another is answered with the
// survivor, as get answers it (REQ-1704).
func (s *Service) BatchGet(ctx context.Context, req Request, in query.BatchGetInput) (Result[query.BatchGetData], *Problem) {
	return s.batchGet(ctx, req, in, true)
}

// BatchGetExact is BatchGet for the ids of objects that are there: an id that no object has is not found, whatever the history says of it.
func (s *Service) BatchGetExact(ctx context.Context, req Request, in query.BatchGetInput) (Result[query.BatchGetData], *Problem) {
	return s.batchGet(ctx, req, in, false)
}

func (s *Service) batchGet(ctx context.Context, req Request, in query.BatchGetInput, resolve bool) (Result[query.BatchGetData], *Problem) {
	if p := s.Ready(); p != nil {
		return Result[query.BatchGetData]{}, p
	}
	rd, who, p := s.who(ctx, req)
	if p != nil {
		return Result[query.BatchGetData]{}, p
	}
	capped := s.capWait(&in.Common)
	ans, err := askBatch(ctx, rd, who, in)
	if err == nil && resolve {
		ans, err = s.batchGetResolving(ctx, req, rd, who, in, ans)
	}
	if err != nil {
		return Result[query.BatchGetData]{}, s.Refuse(req, err)
	}
	res := done(s, ans, capped, readsOfBatch(ans.Data), len(ans.Data.Items))
	res.Meta = s.withHint(ctx, req, res.Meta, res.Reads)
	return res, nil
}

// batchByGet is batch-get for a reader that has no read of many objects: one get for each id. The first answer says the change number it was read at and the
// others are pinned to it, so the objects are of one state of the KG.
func batchByGet(ctx context.Context, rd Reader, who Who, in query.BatchGetInput) (query.Answer[query.BatchGetData], error) {
	var zero query.Answer[query.BatchGetData]
	ids, err := query.CheckBatchGet(in)
	if err != nil {
		return zero, err
	}
	out := query.Answer[query.BatchGetData]{Data: query.BatchGetData{Items: []query.GetData{}, NotFound: []string{}}}
	common := in.Common
	for i, id := range ids {
		one, err := rd.Get(ctx, who, query.GetInput{Common: common, ObjectID: id, Include: in.Include})
		switch {
		case err == nil:
		case kernel.CodeOf(err) == query.CodeObjectNotFound:
			out.Data.NotFound = append(out.Data.NotFound, id)
			continue
		default:
			return zero, err
		}
		if i == 0 || len(out.Data.Items) == 0 {
			out.Meta = one.Meta
			seq := one.Meta.AsOf.ChangeSeq
			common.ChangeSeq, common.KGVersionID = &seq, ""
		}
		out.Data.Items = append(out.Data.Items, one.Data)
	}
	out.Meta.ResultComplete = query.ResultComplete{Total: len(out.Data.Items), Returned: len(out.Data.Items)}
	return out, nil
}
