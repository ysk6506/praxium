package main

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/savedquery"
)

// The save and the removal of a saved query by the desk: a proposal of the definitions where the queries are items of them, the table alone elsewhere (ADR-0208).

// errSavedQueryByProposal is what a direct save is refused with when the saved queries are items of the definitions: a save is a proposal then (ADR-0208).
var errSavedQueryByProposal = kernel.Errorf(kernel.CodeConflict, "a saved query is changed by a proposal of the definitions, not saved directly")

// PlanSavedQuery implements httpapi.SavedQueryProposer.
func (q *queryDesk) PlanSavedQuery(ctx context.Context, id string, in httpapi.SavedQueryInput) (httpapi.SavedQueryPlan, error) {
	doc, err := readDoc(in.Doc)
	if err != nil {
		return httpapi.SavedQueryPlan{}, err
	}
	planned, err := q.svc.PlanSave(ctx, id, savedquery.SaveInput{Doc: doc, CheckKG: in.CheckKG, Actor: in.Actor, IfRevision: in.IfRevision})
	if errors.Is(err, savedquery.ErrNoDefinitions) {
		return httpapi.SavedQueryPlan{}, httpapi.ErrSavedQueryNotProposed
	}
	if err != nil {
		return httpapi.SavedQueryPlan{}, queryRefusal(err)
	}
	return httpapi.SavedQueryPlan{Name: planned.Change.Name, Body: planned.Change.Body, Title: planned.Title, New: planned.Change.MustBeNew, Unchanged: planned.Unchanged}, nil
}

// PlanDeleteSavedQuery implements httpapi.SavedQueryProposer.
func (q *queryDesk) PlanDeleteSavedQuery(ctx context.Context, id string) (httpapi.SavedQueryPlan, error) {
	planned, direct, err := q.svc.PlanDelete(ctx, id)
	if errors.Is(err, savedquery.ErrNoDefinitions) {
		return httpapi.SavedQueryPlan{}, httpapi.ErrSavedQueryNotProposed
	}
	if err != nil {
		return httpapi.SavedQueryPlan{}, queryRefusal(err)
	}
	return httpapi.SavedQueryPlan{Name: id, Remove: true, Title: planned.Title, Direct: direct}, nil
}

// FollowSavedQueries implements httpapi.SavedQueryProposer: the table follows the items of the main line.
func (q *queryDesk) FollowSavedQueries(ctx context.Context) error {
	return q.svc.Sync(ctx, "system")
}

func (q *queryDesk) SaveSavedQuery(ctx context.Context, id string, in httpapi.SavedQueryInput) (httpapi.SavedQueryInfo, error) {
	if q.svc.HasDefinitions() {
		return httpapi.SavedQueryInfo{}, errSavedQueryByProposal
	}
	doc, err := readDoc(in.Doc)
	if err != nil {
		return httpapi.SavedQueryInfo{}, err
	}
	save := savedquery.SaveInput{Doc: doc, CheckKG: in.CheckKG, Actor: in.Actor, IfRevision: in.IfRevision}
	var rec savedquery.Record
	if id == "" {
		rec, err = q.svc.Create(ctx, save)
	} else {
		rec, err = q.svc.Replace(ctx, id, save)
	}
	if err != nil {
		return httpapi.SavedQueryInfo{}, queryRefusal(err)
	}
	return savedInfo(rec), nil
}

func (q *queryDesk) DeleteSavedQuery(ctx context.Context, id, actor string) error {
	if q.svc.HasDefinitions() {
		if _, direct, err := q.svc.PlanDelete(ctx, id); err != nil || !direct {
			return errors.Join(queryRefusal(err), errSavedQueryByProposal)
		}
	}
	return queryRefusal(q.svc.Delete(ctx, id, actor))
}
