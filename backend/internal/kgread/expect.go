package kgread

import (
	"context"
	"io"

	"github.com/ysk6506/praxium/backend/internal/query"
)

type expectBody struct {
	commonBody
	ObjectID   string         `json:"object_id"`
	Identifier *identBody     `json:"identifier"`
	Expected   map[string]any `json:"expected"`
	Since      string         `json:"since"`
}

// Expect asks expect with the typed input (REQ-226).
func (s *Service) Expect(ctx context.Context, req Request, in query.ExpectInput) (Result[query.ExpectData], *Problem) {
	if req.Object == "" {
		req.Object = in.ObjectID
		if in.Identifier != nil {
			req.Object = in.Identifier.Scheme + ":" + in.Identifier.Value
		}
	}
	rf, p := s.ReadFilter(ctx, req)
	if p != nil {
		return Result[query.ExpectData]{}, p
	}
	capped := s.capWait(&in.Common)
	ans, err := s.Queries.Expect(ctx, in, rf)
	if err != nil {
		return Result[query.ExpectData]{}, s.Refuse(req, err)
	}
	return done(s, ans, capped, readsOfExpect(ans.Data), len(ans.Data.Results)), nil
}

// CheckValues reads the JSON body of an expect question and asks it.
func (s *Service) CheckValues(ctx context.Context, req Request, body io.Reader) (Result[query.ExpectData], *Problem) {
	var none Result[query.ExpectData]
	var b expectBody
	if p := s.Ready(); p != nil {
		return none, p
	}
	if p := DecodeBody(body, &b); p != nil {
		return none, p
	}
	if b.ObjectID == "" && b.Identifier == nil {
		return none, missing("object_id")
	}
	if len(b.Expected) == 0 {
		return none, missing("expected")
	}
	common, p := b.common(req.KG)
	if p != nil {
		return none, p
	}
	return s.Expect(ctx, req, query.ExpectInput{Common: common, ObjectID: b.ObjectID, Identifier: identOf(b.Identifier), Expected: b.Expected, Since: b.Since})
}
