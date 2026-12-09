package savedquery

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The saved queries as items of the definition store (REQ-592, ADR-0195). What a person writes is the item (kind definitions.KindSavedQuery, named by the id
// of the query, the body the document); it goes through branches, proposals, approvals and revisions like any definition. The table of saved queries is what
// the server worked out of the items it holds and serves from: the columns, the lowest grade, the state. Sync makes the table follow the main line; a save over
// REST stores the item first and writes the table after.

// DefItem is an item of the definition store the saved queries read.
type DefItem struct {
	ItemID      string
	Name        string
	RevNo       int64
	ContentHash string
	Body        json.RawMessage
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedBy   string
	UpdatedAt   time.Time
}

// DefChange is one wish for an item: a put of a body (with the revision the caller read, or MustBeNew), or a removal.
type DefChange struct {
	Kind   string
	Name   string
	Body   json.RawMessage
	Remove bool
	// IfRev is the revision the caller read; the change is refused as Stale when the item has another. MustBeNew refuses a put over an item that is there.
	IfRev     int64
	MustBeNew bool
}

// Definitions is the definition store as the saved queries and the edge definitions use it: the items of a kind on the main line, and a change of items as one
// new set. Put gives the items as they are after, by name.
type Definitions interface {
	Items(ctx context.Context, kind string) ([]DefItem, error)
	Put(ctx context.Context, changes []DefChange, actor, message string) (map[string]DefItem, error)
}

// ItemID is the ID of the item of a saved query.
func ItemID(id string) string { return definitions.SavedQueryItemPrefix + id }

// docOf reads the document of an item. A body that is not a document is a record that cannot work; the check that stored it would not have let it in.
func docOf(it DefItem) (Doc, error) {
	var doc Doc
	if err := json.Unmarshal(it.Body, &doc); err != nil {
		return doc, kernel.Wrap(kernel.CodeInvalidValue, err, "the item "+it.ItemID+" is not a saved query")
	}
	return doc.Normalize(), nil
}

// bodyOf is the body of the item a document makes.
func bodyOf(doc Doc) json.RawMessage { return asJSON(doc.Normalize()) }

// Sync makes the table follow the saved queries of the main line: an item that is new or has another content than the row was prepared from is prepared
// again and kept, a row whose item is gone is deleted, and a row that was written before the kind existed (no content hash) is moved into the store first.
// It is what the server does when it starts and when it follows a head with other items. A check that could not be made leaves the row as it was.
func (s *Service) Sync(ctx context.Context, actor string) error {
	if s.defs == nil {
		return nil
	}
	if err := s.adopt(ctx, actor); err != nil {
		return err
	}
	items, err := s.defs.Items(ctx, definitions.KindSavedQuery)
	if err != nil {
		return err
	}
	recs, err := s.list(ctx)
	if err != nil {
		return err
	}
	have := map[string]Record{}
	for _, r := range recs {
		have[r.Doc.ID] = r
	}
	failed := s.followItems(ctx, items, have, actor)
	return errors.Join(append(failed, s.removeGone(ctx, items, have)...)...)
}

// followItems prepares the items that are new or have another content than their row was made from.
func (s *Service) followItems(ctx context.Context, items []DefItem, have map[string]Record, actor string) []error {
	var failed []error
	for _, it := range items {
		if rec, ok := have[it.Name]; ok && rec.ContentHash == it.ContentHash && rec.Revision == it.RevNo {
			continue
		}
		if err := s.follow(ctx, it, have[it.Name], actor); err != nil {
			failed = append(failed, err)
			s.log.Warn("a saved query of the definitions could not be kept", slog.String("id", it.Name), slog.String("error", err.Error()))
		}
	}
	return failed
}

// removeGone deletes the rows whose item is gone. A row with no content hash was written before the kind existed and has no item to be gone from.
func (s *Service) removeGone(ctx context.Context, items []DefItem, have map[string]Record) []error {
	seen := map[string]bool{}
	for _, it := range items {
		seen[it.Name] = true
	}
	var failed []error
	for id, rec := range have {
		if seen[id] || rec.ContentHash == "" {
			continue
		}
		if err := s.remove(ctx, id); err != nil && kernel.CodeOf(err) != kernel.CodeNotFound {
			failed = append(failed, err)
		}
	}
	return failed
}

// follow prepares the item and keeps its row. A document that is wrong, or that the database cannot prepare, is a row that is broken with the reason: it was
// stored by a change that is not this server's (an import, a branch), so the row says it does not work and why.
func (s *Service) follow(ctx context.Context, it DefItem, old Record, actor string) error {
	doc, err := docOf(it)
	now := s.clock.Now().UTC()
	rec := Record{Doc: doc, Revision: it.RevNo, Status: StatusOK, Columns: []Column{}, Problems: []Problem{}, CheckedKG: DefaultKG, CheckedAt: now,
		CreatedBy: it.CreatedBy, CreatedAt: orNow(it.CreatedAt, now), UpdatedBy: it.UpdatedBy, UpdatedAt: orNow(it.UpdatedAt, now), ItemID: it.ItemID, ContentHash: it.ContentHash}
	if err != nil {
		rec.Doc.ID, rec.Status = it.Name, StatusBroken
		rec.Problems = []Problem{problem("", CodeValue, "%s", err.Error())}
		return s.keep(ctx, rec, old)
	}
	v, err := s.Check(ctx, doc, DefaultKG, actor)
	if err != nil {
		return err
	}
	rec.Problems = nonNilProblems(v.Problems)
	if len(Errors(v.Problems)) > 0 {
		rec.Status = StatusBroken
	} else {
		rec.Columns, rec.MinGrade, rec.Estimate = nonNilColumns(v.Columns), v.MinGrade, v.Estimate
	}
	return s.keep(ctx, rec, old)
}

// keep writes the record of an item: a new row, or the row that was there made over (a row that was written by another path, with no item, is taken over).
func (s *Service) keep(ctx context.Context, rec, old Record) error {
	if old.Doc.ID == "" {
		return s.refuse(s.insert(ctx, rec))
	}
	rec.CreatedBy, rec.CreatedAt = old.CreatedBy, old.CreatedAt
	return s.refuse(s.replace(ctx, rec, old.Revision))
}

// adopt moves the rows that were written before the kind existed into the store, as one change: their documents become items, and the rows become the
// records of those items with the revision the item has. Nothing is prepared again: the check that wrote the row stands.
func (s *Service) adopt(ctx context.Context, actor string) error {
	recs, err := s.list(ctx)
	if err != nil {
		return err
	}
	var legacy []Record
	for _, r := range recs {
		if r.ContentHash == "" {
			legacy = append(legacy, r)
		}
	}
	if len(legacy) == 0 {
		return nil
	}
	changes := make([]DefChange, len(legacy))
	for i, r := range legacy {
		changes[i] = DefChange{Kind: definitions.KindSavedQuery, Name: r.Doc.ID, Body: bodyOf(r.Doc)}
	}
	got, err := s.defs.Put(ctx, changes, actor, "move the saved queries of the table into the definition store (ADR-0195)")
	if err != nil {
		return err
	}
	for _, r := range legacy {
		it, ok := got[r.Doc.ID]
		if !ok {
			continue
		}
		moved := r
		moved.ItemID, moved.ContentHash, moved.Revision = it.ItemID, it.ContentHash, it.RevNo
		if err := s.replace(ctx, moved, r.Revision); err != nil {
			return err
		}
	}
	s.log.Info("the saved queries of the table are in the definition store", slog.Int("moved", len(legacy)))
	return nil
}

func orNow(t, now time.Time) time.Time {
	if t.IsZero() {
		return now
	}
	return t.UTC()
}

// ErrItemExists and ErrItemStale are what a store of definitions answers a put that cannot be made: the item is there when it must be new, or it has
// another revision than the one the caller read.
var (
	ErrItemExists = errors.New("the item is there already")
	ErrItemStale  = errors.New("the item has another revision than the one that was read")
)

// saveItem stores the query as an item of the definition store and keeps its row. rec is the record the check made; old is the row there was.
func (s *Service) saveItem(ctx context.Context, in SaveInput, doc Doc, rec Record, old *Record) (Record, error) {
	change := DefChange{Kind: definitions.KindSavedQuery, Name: doc.ID, Body: bodyOf(doc), MustBeNew: old == nil}
	if old != nil {
		change.IfRev = old.Revision
	}
	got, err := s.defs.Put(ctx, []DefChange{change}, in.Actor, "saved query "+doc.ID)
	switch {
	case errors.Is(err, ErrItemExists):
		return Record{}, kernel.Errorf(kernel.CodeConflict, "there is a saved query %q already", doc.ID)
	case errors.Is(err, ErrItemStale):
		return Record{}, &Stale{ID: doc.ID}
	case err != nil:
		return Record{}, err
	}
	it := got[doc.ID]
	rec.Revision, rec.ItemID, rec.ContentHash = it.RevNo, it.ItemID, it.ContentHash
	if old == nil {
		return rec, s.refuse(s.insert(ctx, rec))
	}
	rec.CreatedBy, rec.CreatedAt = old.CreatedBy, old.CreatedAt
	return rec, s.refuse(s.replace(ctx, rec, old.Revision))
}

// deleteItem removes the item of the query and its row.
func (s *Service) deleteItem(ctx context.Context, id, actor string) error {
	rec, err := s.read(ctx, id)
	if err != nil {
		return err
	}
	if rec.ItemID != "" {
		if _, err := s.defs.Put(ctx, []DefChange{{Kind: definitions.KindSavedQuery, Name: id, Remove: true}}, actor, "remove the saved query "+id); err != nil {
			return err
		}
	}
	return s.remove(ctx, id)
}
