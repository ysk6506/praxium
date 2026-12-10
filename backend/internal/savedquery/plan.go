package savedquery

import (
	"context"
	"errors"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A save or a removal as a change that goes the way of every change of the definitions (ADR-0208). The service checks the definition as a save does and says
// the change it would make to the definition store; it does not make it. The one who made the call puts the change in a proposal, which is graded, approved
// and merged as any other; the table follows the main line when the change is merged (Sync).

// ErrNoDefinitions is what a plan answers when the saved queries are not items of a definition store (a server without a data folder keeps them in the table
// alone): the change has no proposal to go in.
var ErrNoDefinitions = errors.New("the saved queries are not kept in a definition store here")

// Planned is the change a save or a removal makes to the definition store, checked and not made.
type Planned struct {
	Change DefChange
	// Title names the proposal.
	Title string
	// Unchanged is true for a put of the content the head holds already: there is nothing to propose, and Item is what is stored.
	Unchanged bool
	Item      DefItem
}

// HasDefinitions says whether the saved queries are items of a definition store.
func (s *Service) HasDefinitions() bool { return s.defs != nil }

// PlanSave checks a definition as Create and Replace do and gives the change it makes: id is empty for a new query, and for a replace it is the query and
// IfRevision the revision the caller read. Nothing is kept.
func (s *Service) PlanSave(ctx context.Context, id string, in SaveInput) (Planned, error) {
	if s.defs == nil {
		return Planned{}, ErrNoDefinitions
	}
	doc := in.Doc.Normalize()
	if id != "" && doc.ID != id {
		return Planned{}, &InvalidError{Problems: []Problem{problem("/id", CodeValue, "the id of a saved query is not changed: save a new query")}}
	}
	v, err := s.Check(ctx, doc, in.CheckKG, in.Actor)
	if err != nil {
		return Planned{}, err
	}
	if errs := Errors(v.Problems); len(errs) > 0 {
		return Planned{}, &InvalidError{Problems: errs}
	}
	cur, err := s.currentOf(ctx, id, doc.ID, in.IfRevision)
	if err != nil {
		return Planned{}, err
	}
	body := bodyOf(doc)
	p := Planned{Change: DefChange{Kind: definitions.KindSavedQuery, Name: doc.ID, Body: body, MustBeNew: cur == nil, IfRev: in.IfRevision}, Title: "saved query " + doc.ID}
	if cur != nil {
		same, err := sameBody(body, cur)
		if err != nil {
			return Planned{}, err
		}
		if same {
			p.Unchanged, p.Item = true, *cur
		}
	}
	return p, nil
}

// currentOf finds the item of the saved query the save is about and refuses what cannot be saved: a tool name that another query has, a new query whose id
// is taken, a change of a query that is not there or whose revision is not the one asked for. It is nil for a query that is new.
func (s *Service) currentOf(ctx context.Context, id, docID string, ifRev int64) (*DefItem, error) {
	items, err := s.defs.Items(ctx, definitions.KindSavedQuery)
	if err != nil {
		return nil, err
	}
	var cur *DefItem
	for i, it := range items {
		if it.Name == docID {
			cur = &items[i]
		}
		if it.Name != docID && ToolName(it.Name) == ToolName(docID) {
			return nil, &InvalidError{Problems: []Problem{problem("/id", CodeToolName, "%s", (&ToolNameTaken{ID: docID, Other: it.Name}).Error())}}
		}
	}
	switch {
	case id == "" && cur != nil:
		return nil, kernel.Errorf(kernel.CodeConflict, "there is a saved query %q already", docID)
	case id != "" && (cur == nil || cur.RevNo != ifRev):
		return nil, &Stale{ID: id}
	}
	return cur, nil
}

// sameBody says whether the document is the one the item already holds.
func sameBody(body []byte, cur *DefItem) (bool, error) {
	norm, err := definitions.NormalizeBody(body)
	if err != nil {
		return false, err
	}
	hash, err := definitions.RevisionHash(definitions.KindSavedQuery, 1, norm)
	return err == nil && hash == cur.ContentHash, nil
}

// PlanDelete gives the change that removes a saved query. A row that no item stands behind (one that was written before the kind existed and is not moved
// yet) has no proposal: Direct says the caller deletes the row.
func (s *Service) PlanDelete(ctx context.Context, id string) (plan Planned, direct bool, err error) {
	if s.defs == nil {
		return Planned{}, false, ErrNoDefinitions
	}
	rec, err := s.read(ctx, id)
	if err != nil {
		return Planned{}, false, err
	}
	if rec.ItemID == "" {
		return Planned{}, true, nil
	}
	return Planned{Change: DefChange{Kind: definitions.KindSavedQuery, Name: id, Remove: true, IfRev: rec.Revision}, Title: "remove the saved query " + id}, false, nil
}
