package definitions

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"sync/atomic"
	"time"
)

// The audit of the definitions (ADR-0247): the one place that every change of the definitions passes is the write of a set (applyOn), so that is where
// the service tells who changed what. A direct apply, the merge of a proposal, a revert and a restore, and the command line all end there, so a route that
// is added or changed later cannot leave a change out. What is told names ids, kinds, numbers and the names of the fields that changed, and never a value.

// The operations of an item in a change.
const (
	OpAdded   = "added"
	OpChanged = "changed"
	OpRemoved = "removed"
)

// MaxAuditItems is how many items a record names; the rest are counted in Omitted. A set that an import made may hold thousands of them.
const MaxAuditItems = 200

// maxAuditKeys is how many names of fields a record gives for one item.
const maxAuditKeys = 30

// maxKeyDepth is how deep a changed field is named ("connection.host" is two levels).
const maxKeyDepth = 3

// ItemChange is what a set did to one item: its kind and id, the revision it came to (0 for a removal) and the names of the fields of its document that
// differ from the revision before (empty for a new item or a removal).
type ItemChange struct {
	ItemID   string
	Kind     string
	Name     string
	Op       string
	Revision int64
	Keys     []string
}

// ChangeRecord says that a set of the definitions was made: who, when, which set and how it came to be, and what it did to which items.
type ChangeRecord struct {
	At          time.Time
	Actor       Actor
	SetNo       int64
	ParentSetNo int64
	Origin      Origin
	ProposalID  string
	Items       []ItemChange
	// Omitted is how many more items the set changed than Items names.
	Omitted int
}

// ExportedItem is one definition that was handed out.
type ExportedItem struct {
	ItemID   string
	Kind     string
	Name     string
	Revision int64
}

// ExportRecord says that definitions were handed out as a document: who, when, from which set and which items. It holds no document.
type ExportRecord struct {
	At      time.Time
	Actor   Actor
	SetNo   int64
	Items   []ExportedItem
	Omitted int
}

// Auditor is told of the changes and of the exports. It must be quick and must not call the service. A failure to keep a line is the auditor's to
// report: the change is made already and stays, so the service does not undo anything for it.
type Auditor interface {
	Changed(ctx context.Context, r ChangeRecord)
	Exported(ctx context.Context, r ExportRecord)
}

// auditorPtr is the pointer the service keeps the auditor in.
type auditorPtr = atomic.Pointer[Auditor]

// SetAuditor sets who is told of the changes and the exports (nil tells nobody). A server or a command sets it once for the service it opens.
func (s *Service) SetAuditor(a Auditor) {
	if a == nil {
		s.auditor.Store(nil)
		return
	}
	s.auditor.Store(&a)
}

// RecordExport tells the auditor that the items were handed out as a document. It is for the caller that reads definitions out (a route, a command),
// since a read changes nothing in the store. A call with no item tells nothing.
func (s *Service) RecordExport(ctx context.Context, actor Actor, setNo int64, items []ExportedItem) {
	a := s.auditor.Load()
	if a == nil || len(items) == 0 {
		return
	}
	r := ExportRecord{At: s.now(), Actor: actor, SetNo: setNo, Items: items}
	if len(items) > MaxAuditItems {
		r.Items, r.Omitted = items[:MaxAuditItems], len(items)-MaxAuditItems
	}
	(*a).Exported(ctx, r)
}

// auditChange tells the auditor what the set that was just written did. head is the set before it. It reads what it needs from the store after the
// write; what it cannot read it leaves out and still tells the change.
func (s *Service) auditChange(ctx context.Context, head *Set, p planned, in ApplyInput, changes []Change, proposalID string) {
	a := s.auditor.Load()
	if a == nil {
		return
	}
	items := s.itemChanges(ctx, head, p, changes)
	r := ChangeRecord{At: p.set.CreatedAt, Actor: in.Actor, SetNo: p.set.No, ParentSetNo: p.set.ParentNo, Origin: p.set.Origin, ProposalID: proposalID, Items: items}
	if len(items) > MaxAuditItems {
		r.Items, r.Omitted = items[:MaxAuditItems], len(items)-MaxAuditItems
	}
	(*a).Changed(ctx, r)
}

// itemChanges lists what the set did to each item, by id: the items it added, the ones it changed (with the fields that differ from the revision
// the head had) and the ones it removed.
func (s *Service) itemChanges(ctx context.Context, head *Set, p planned, changes []Change) []ItemChange {
	added := map[string]bool{}
	for _, it := range p.write.Items {
		added[it.ID] = true
	}
	ids := make([]string, 0, len(p.write.Revisions)+len(changes))
	for _, rev := range p.write.Revisions {
		ids = append(ids, rev.ItemID)
	}
	for _, c := range changes {
		if c.Remove {
			ids = append(ids, c.ItemID)
		}
	}
	known, _ := s.store.Items(ctx, ids)
	oldBodies := s.oldBodies(ctx, head, p)
	var items []ItemChange
	for _, rev := range p.write.Revisions {
		it := known[rev.ItemID]
		ic := ItemChange{ItemID: rev.ItemID, Kind: it.Kind, Name: it.Name, Op: OpChanged, Revision: rev.RevNo}
		if added[rev.ItemID] {
			ic.Op = OpAdded
		} else {
			ic.Keys = changedKeys(oldBodies[rev.ItemID], rev.Body)
		}
		items = append(items, ic)
	}
	for _, c := range changes {
		if c.Remove {
			it := known[c.ItemID]
			items = append(items, ItemChange{ItemID: c.ItemID, Kind: it.Kind, Name: it.Name, Op: OpRemoved})
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ItemID < items[j].ItemID })
	return items
}

// oldBodies reads the documents of the revisions the head had of the items the set wrote; what it cannot read it leaves out.
func (s *Service) oldBodies(ctx context.Context, head *Set, p planned) map[string]json.RawMessage {
	cur := entryMap(head)
	var olds []RevRef
	for _, rev := range p.write.Revisions {
		if e, ok := cur[rev.ItemID]; ok {
			olds = append(olds, RevRef{ItemID: rev.ItemID, RevNo: e.RevNo})
		}
	}
	out := map[string]json.RawMessage{}
	if got, err := s.store.Revisions(ctx, olds); err == nil {
		for _, r := range got {
			out[r.ItemID] = r.Body
		}
	}
	return out
}

// changedKeys names the fields in which two documents differ, sorted, as paths ("connection.host"); it never holds a value. A document that is not a
// JSON object is named as a whole.
func changedKeys(before, after json.RawMessage) []string {
	var a, b any
	if json.Unmarshal(before, &a) != nil || json.Unmarshal(after, &b) != nil {
		return []string{"(document)"}
	}
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if !aok || !bok {
		if reflect.DeepEqual(a, b) {
			return nil
		}
		return []string{"(document)"}
	}
	var out []string
	diffKeys("", am, bm, 1, &out)
	sort.Strings(out)
	if len(out) > maxAuditKeys {
		out = append(out[:maxAuditKeys], "...")
	}
	return out
}

func diffKeys(prefix string, a, b map[string]any, depth int, out *[]string) {
	seen := map[string]bool{}
	for k, av := range a {
		seen[k] = true
		bv, ok := b[k]
		if !ok {
			*out = append(*out, prefix+k)
			continue
		}
		diffValue(prefix+k, av, bv, depth, out)
	}
	for k := range b {
		if !seen[k] {
			*out = append(*out, prefix+k)
		}
	}
}

func diffValue(path string, av, bv any, depth int, out *[]string) {
	am, aok := av.(map[string]any)
	bm, bok := bv.(map[string]any)
	if aok && bok && depth < maxKeyDepth {
		diffKeys(path+".", am, bm, depth+1, out)
		return
	}
	if !reflect.DeepEqual(av, bv) {
		*out = append(*out, path)
	}
}
