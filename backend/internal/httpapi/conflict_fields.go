package httpapi

import (
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// changed_fields of a 412 (ADR-0253 decision 2) is the list of the pointers of the values that differ between what the caller read and what the resource is now.
// It is told only when the server holds the revision the caller read: an item of the definitions keeps every revision, so the tag the caller sent ("r3") names a
// revision, and the two documents are compared. A resource that keeps no earlier form (a secret, a grant, a saved query, a graph store, an alert) gives no list at
// all: an empty list would say "nothing changed", which is not what the server knows.

// RevisionOfETag is the revision number a tag of an item names ("r3", also as a weak tag, also the first of a list); false for any other tag.
func RevisionOfETag(tag string) (int64, bool) {
	first, _, _ := strings.Cut(tag, ",")
	first = strings.Trim(strings.TrimPrefix(strings.TrimSpace(first), "W/"), `"`)
	number, ok := strings.CutPrefix(first, "r")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(number, 10, 64)
	return n, err == nil && n > 0
}

// ChangedSince lists the pointers that differ between the revision the tag sent names and the revision current, from the revisions an item has had. It gives nil
// when the server cannot tell (the tag names no revision of the item), and a list that is not nil, empty when the two documents are the same.
func ChangedSince(revs []definitions.Revision, sent string, current int64) []string {
	no, ok := RevisionOfETag(sent)
	if !ok {
		return nil
	}
	before, okBefore := pickRevision(revs, no)
	after, okAfter := pickRevision(revs, current)
	if !okBefore || !okAfter {
		return nil
	}
	diff, err := diffBodies(before.Body, after.Body)
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(diff))
	for _, d := range diff {
		if !seen[d.Pointer] {
			seen[d.Pointer] = true
			out = append(out, d.Pointer)
		}
	}
	sort.Strings(out)
	return out
}

// changedSinceRead is ChangedSince for an item whose history the open changes service holds; nil when it cannot tell.
func (c *call) changedSinceRead(ch *DefinitionChanges, itemID, sent string, current int64) []string {
	if ch == nil || itemID == "" {
		return nil
	}
	revs, err := ch.Svc.ItemHistory(c.r.Context(), itemID)
	if err != nil {
		return nil
	}
	return ChangedSince(revs, sent, current)
}
