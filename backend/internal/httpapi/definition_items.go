package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// The definition items of the kinds source and mapping (REQ-438, REQ-485, REQ-496, source-editing.md 1.2 and 4): a document is an
// item, the routes list them, read one with its history, check a change without storing it, preview what a mapping makes of a sample
// and plan a change of the head of the definitions that goes in a proposal. They are the transport of the service that holds the definition store
// (cmd/praxium): they judge the role, read the request, ask the service and say its answer or its refusal in the words of the contract.
// A document never holds a value of a secret (it refers to one), and what the answers say of a sample is cut to counts for a caller
// who may not inspect sources.

// DefinitionItems is what the routes need of the service that holds the definition store.
type DefinitionItems interface {
	// Items are the sources and mappings of the head of the definitions, without their documents.
	Items(ctx context.Context) (ItemList, error)
	// Item is one of them with its document and the revisions it had; an item that is not a source or a mapping is not found.
	Item(ctx context.Context, id string) (ItemDetail, error)
	// Check judges a change as Apply does, and stores nothing: every problem is told, none is an error of the call.
	Check(ctx context.Context, in ItemsInput) (ItemsVerdict, error)
	// Plan judges a change as a proposal of the definitions needs it and gives the changes it makes, or tells why it cannot be made (the errors of
	// this file). Nothing is stored: the changes go in a proposal like any other. A change that holds a change of the connection of a source is
	// refused unless who.AllowConnection.
	Plan(ctx context.Context, in ItemsInput, who ItemsWho) (ItemsPlanned, error)
	// Preview computes what the rows of a sample make of a mapping, with no secret and no request to a source.
	Preview(ctx context.Context, in PreviewInput) (PreviewResult, error)
	// Lineage is the lineage of the sources and mappings of the head of the definitions, with the definition set it is of (REQ-172).
	Lineage(ctx context.Context) (*lineage.Graph, error)
}

// ItemsInput is a change to the items: the message of the whole and the items it changes. An item that exists is named by its id with
// the tag it was read with; a new one by its kind and its name.
type ItemsInput struct {
	Message string
	Items   []ItemInput
	// ByName says an item that exists is named by its kind and name and needs no tag: the caller holds it to the tag in another way (the
	// If-Match of a route that writes one item).
	ByName bool
	// DocumentsOnly asks for the judgement of each document by itself, with no look at the set it makes (a batch of a branch is one part of a change that
	// the check of the proposal judges whole).
	DocumentsOnly bool
}

// ItemInput is one item of a change. Body is the whole document; a partial write is not taken.
type ItemInput struct {
	ItemID, IfMatch, Kind, Name string
	Body                        json.RawMessage
	// Remove takes the item out of the definitions; Body is then empty.
	Remove bool
	// Elsewhere says the item is of a kind another service plans: it is left out here and keeps its place in the list, so that the pointers of the answer
	// are those of the request.
	Elsewhere bool
}

// ItemsWho is who applies a change and what the role table lets them do.
type ItemsWho struct {
	ID string
	// AllowConnection says the caller holds both abilities, edit_definitions and run_sources (REQ-439).
	AllowConnection bool
}

// ItemList is the items of the head of the definitions.
type ItemList struct {
	SetNo   int64
	SetHash string
	Items   []ItemInfo
}

// ItemInfo is an item without its document. Disabled is nil for a mapping.
type ItemInfo struct {
	ItemID, Kind, Name string
	Revision           int64
	ContentHash        string
	Disabled           *bool
}

// ETag is the tag a caller sends back as if_match: it names the revision the caller read.
func (i ItemInfo) ETag() string { return ItemETag(i.Revision) }

// ItemETag is the tag of a revision of an item.
func ItemETag(revision int64) string { return fmt.Sprintf("\"r%d\"", revision) }

// ItemDetail is one item with its document and its revisions, the newest first.
type ItemDetail struct {
	ItemInfo
	SetNo   int64
	Body    json.RawMessage
	History []ItemRevision
}

// ItemRevision is one revision of an item.
type ItemRevision struct {
	Revision    int64
	ContentHash string
	CreatedBy   string
	Message     string
	CreatedAt   time.Time
	// Current says the head holds this revision.
	Current bool
}

// ItemProblem is one thing wrong in a change: where it is (a pointer into the body of the request), which item of the request, the
// document and the stable code and params of the definition error, and its sentence.
type ItemProblem struct {
	Item     int
	Document string
	Pointer  string
	Code     string
	Params   map[string]any
	Message  string
	// Changed is for conflict.version_mismatch: the pointers that differ between the revision the caller read and the current one; nil when unknown.
	Changed []string
}

// ItemVerdict is what a check says of one item of a change: whether it adds, changes or leaves the item, and whether it touches the
// connection of a source (Change "connection": the caller needs edit_definitions and run_sources) or only the mapping.
type ItemVerdict struct {
	Item        int
	ItemID      string
	Kind, Name  string
	Status      string // new, changed or unchanged
	Change      string // connection or mapping
	Reasons     []string
	Revision    int64 // the revision it has after the apply, 0 in a check
	ContentHash string
}

// ItemsVerdict is the answer of a check.
type ItemsVerdict struct {
	Problems []ItemProblem
	// Omitted is how many problems were left out beyond the most a check lists.
	Omitted int
	Items   []ItemVerdict
}

// ItemsPlanned is what a change of the items makes of the definitions: the changes of the items, in the order of the request, and what
// each item is.
type ItemsPlanned struct {
	Changes []definitions.Change
	Items   []ItemVerdict
}

// The refusals of the service, which the routes turn into the codes of the contract. Each says which item of the request it is about.
type (
	// ItemsInvalid is a change that is wrong; its problems are all of the same step (the shape of the items, or the compile of the set).
	ItemsInvalid struct {
		Problems []ItemProblem
		Omitted  int
	}
	// ItemsNeedConnection is a change of the connection of a source by a caller who lacks run_sources.
	ItemsNeedConnection struct {
		Item    int
		Reasons []string
	}
	// ItemsStale is an item whose revision is not the one the caller read; Current is the tag of the revision it has now.
	ItemsStale struct {
		Item            int
		ItemID, Current string
		// Sent is the tag the caller read the item with. Changed are the pointers that differ between that revision and the current one, nil when the
		// service cannot tell (the answer then leaves changed_fields out).
		Sent    string
		Changed []string
	}
	// ItemsNameTaken is a new item whose name another item of its kind has.
	ItemsNameTaken struct {
		Item               int
		Kind, Name, ItemID string
	}
	// ItemsMissing is an item the request names by an id that no source or mapping has.
	ItemsMissing struct {
		Item   int
		ItemID string
	}
	// ItemsBusy is a definition store that another praxium holds now; the call may be made again.
	ItemsBusy struct{ Reason string }
)

func (e *ItemsInvalid) Error() string {
	lines := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		lines = append(lines, p.Pointer+": "+p.Message)
	}
	return strings.Join(lines, "\n")
}
func (e *ItemsNeedConnection) Error() string {
	return fmt.Sprintf("item %d changes the connection of a source (%s): edit_definitions and run_sources are needed", e.Item, strings.Join(e.Reasons, ", "))
}
func (e *ItemsStale) Error() string {
	return fmt.Sprintf("item %d (%s) has the revision %s now", e.Item, e.ItemID, e.Current)
}
func (e *ItemsNameTaken) Error() string {
	return fmt.Sprintf("item %d: the %s %s exists (%s)", e.Item, e.Kind, e.Name, e.ItemID)
}
func (e *ItemsMissing) Error() string {
	return fmt.Sprintf("item %d: no source or mapping %s", e.Item, e.ItemID)
}
func (e *ItemsBusy) Error() string { return e.Reason }

// PreviewInput asks for the preview of a mapping by the rows of a sample. Items are put over the head as an apply puts them (none
// previews what is stored). MappingID names the mapping that is previewed; it may be left out when the set has one. Samples are
// the records by dataset id, JSON values as an API gives them; MaxRows is the most rows of one dataset (0 is the default).
type PreviewInput struct {
	Items     []ItemInput
	MappingID string
	Samples   map[string][]json.RawMessage
	MaxRows   int
}

// PreviewResult is what the rows of the sample make of the mapping. It holds values of the source (keys, sentences of problems);
// the route cuts them for a caller who may not inspect sources.
type PreviewResult struct {
	SourceID, MappingID string
	Datasets            []PreviewDataset
	Links               []PreviewLink
	Problems            []PreviewProblem
	// Unchecked is what a sample cannot tell.
	Unchecked []string
	MaxRows   int
}

// PreviewDataset is what the rows of one dataset make of it.
type PreviewDataset struct {
	Dataset                                                     string
	Rows, Records, Unreadable, Skipped, Filtered, DuplicateKeys int
	Feeds                                                       []PreviewFeed
}

// PreviewFeed is what one feed makes of the rows of its dataset.
type PreviewFeed struct {
	Feed, ObjectType                    string
	Keyed, Distinct, NoIdentity, Claims int
}

// PreviewLink is what one link definition makes of the sample.
type PreviewLink struct {
	Link, LinkType      string
	FromEnds, ToEnds    int
	Matched, OutsideMay int
	ToDatasetGiven      bool
}

// PreviewProblem is a row a run would set aside. Key and Reason may hold values of the source.
type PreviewProblem struct {
	Dataset, Feed, Kind, Field, Key, Reason string
	Row                                     int
}
