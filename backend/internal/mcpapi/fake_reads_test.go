package mcpapi

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// fakeReads is the reader of the built-in reads that the tools ask, over a few objects that are made here: 4 racks and 12 servers in them. It keeps who asked
// and what was asked, so that the tests tell what the tool sends and how it makes the answer; the reads themselves are tested where they are made (adapter.kgsql).
type fakeReads struct {
	mu    sync.Mutex
	who   []kgread.Who
	finds []query.FindInput
	gets  []query.GetInput
	reach []query.ReachInput
	// gate holds a read of the reachable set until it is closed.
	gate chan struct{}
	// reached is what the read of the reachable set gives, and truncated says it was cut.
	reached   []query.ReachItem
	truncated bool
	problem   error
}

var _ kgread.Reader = (*fakeReads)(nil)

func (f *fakeReads) racks() []string {
	var out []string
	for i := 0; i < 4; i++ {
		out = append(out, fmt.Sprintf("ob_rack_%02d", i))
	}
	return out
}

func (f *fakeReads) servers() []string {
	var out []string
	for i := 0; i < 12; i++ {
		out = append(out, fmt.Sprintf("ob_srv_%02d", i))
	}
	return out
}

func (f *fakeReads) typeOf(id string) (string, bool) {
	for _, r := range f.racks() {
		if r == id {
			return "Rack", true
		}
	}
	for _, s := range f.servers() {
		if s == id {
			return "PhysicalServer", true
		}
	}
	return "", false
}

func (f *fakeReads) check(who kgread.Who, kg string) error {
	f.mu.Lock()
	f.who = append(f.who, who)
	f.mu.Unlock()
	if kg != "main" && kg != "main-kg" && kg != testKGID { // the KG by its alias, its name or its id
		return kernel.Errorf(graph.CodeKGNotFound, "no KG %q", kg)
	}
	if f.problem != nil {
		return f.problem
	}
	return nil
}

func envelopeOf(rc query.ResultComplete) query.Envelope {
	return query.Envelope{AsOf: query.AsOf{KGID: testKGID, KGAlias: &testKGAlias, Generation: 3, ChangeSeq: 41}, VolatileAsOf: "current", ServedBy: query.ServedBy{Role: "api_sql"},
		ResultComplete: rc, ModelLimits: []string{}, Warnings: []string{}}
}

func (f *fakeReads) Find(_ context.Context, who kgread.Who, in query.FindInput) (query.Answer[query.FindData], error) {
	var zero query.Answer[query.FindData]
	if err := f.check(who, in.KG); err != nil {
		return zero, err
	}
	f.mu.Lock()
	f.finds = append(f.finds, in)
	f.mu.Unlock()
	var ids []string
	switch in.ObjectType {
	case "Rack":
		ids = f.racks()
	case "PhysicalServer":
		ids = f.servers()
	case "":
		ids = append(f.racks(), f.servers()...)
	default:
		return zero, kernel.Errorf(kernel.CodeInvalidValue, "no object type %q", in.ObjectType)
	}
	sort.Strings(ids)
	start := 0
	if in.Cursor != "" {
		c, err := query.DecodeCursor(in.Cursor, "find")
		if err != nil {
			return zero, err
		}
		for start < len(ids) && ids[start] <= c.After {
			start++
		}
	}
	limit := in.Limit
	if limit == 0 {
		limit = query.DefaultLimit
	}
	page := ids[start:]
	rc := query.ResultComplete{Total: len(ids)}
	if len(page) > limit {
		page = page[:limit]
		next := query.Cursor{Gen: 3, Query: "find", After: page[len(page)-1]}.Encode()
		reason := "limit"
		rc.Truncated, rc.Reason, rc.NextCursor = true, &reason, &next
	}
	rc.Returned = len(page)
	var items []query.FindItem
	for _, id := range page {
		t, _ := f.typeOf(id)
		items = append(items, query.FindItem{ObjectID: id, ObjectType: t, DisplayName: "name of " + id, MatchedOn: []string{"object_type"}})
	}
	data := query.FindData{CountsByType: []query.TypeCount{{ObjectType: in.ObjectType, Count: len(ids)}}, Items: items}
	return query.Answer[query.FindData]{Meta: envelopeOf(rc), Data: data}, nil
}

func (f *fakeReads) Get(_ context.Context, who kgread.Who, in query.GetInput) (query.Answer[query.GetData], error) {
	var zero query.Answer[query.GetData]
	if err := f.check(who, in.KG); err != nil {
		return zero, err
	}
	f.mu.Lock()
	f.gets = append(f.gets, in)
	f.mu.Unlock()
	t, ok := f.typeOf(in.ObjectID)
	if !ok {
		return zero, kernel.Errorf(query.CodeObjectNotFound, "no object %s", in.ObjectID)
	}
	data := query.GetData{Object: query.ObjectRef{ObjectID: in.ObjectID, ObjectType: t, DisplayName: "name of " + in.ObjectID}, Valid: query.Valid{FromChangeSeq: 2}}
	for _, inc := range in.Include {
		switch inc {
		case query.IncludeAttributes:
			data.Attributes = []query.AttributeValue{{Name: "name", Value: "name of " + in.ObjectID, Grade: "fact", Basis: "configured"},
				{Name: "serial", Value: nil, Grade: "unknown", Basis: "declared"}}
		case query.IncludeIdentifiers:
			data.Identifiers = []query.IdentifierItem{{Scheme: "serial", Value: "SN-" + in.ObjectID}}
		case query.IncludeLinkCounts:
			data.LinkCounts = &query.LinkCounts{Out: 1, Groups: []query.LinkCountGroup{{LinkType: "CONTAINS", Direction: "out", Count: 1}}}
		case query.IncludeProvenance:
			data.ProvenanceRefs = []string{"src/1"}
		case query.IncludeEvidence:
			return zero, kernel.Errorf(query.CodeIncludeUnknown, "evidence is not a part of this read")
		}
	}
	return query.Answer[query.GetData]{Meta: envelopeOf(query.ResultComplete{Total: 1, Returned: 1}), Data: data}, nil
}

func (f *fakeReads) Neighbors(_ context.Context, who kgread.Who, in query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	var zero query.Answer[query.NeighborsData]
	if err := f.check(who, in.KG); err != nil {
		return zero, err
	}
	t, ok := f.typeOf(in.ObjectID)
	if !ok {
		return zero, kernel.Errorf(query.CodeObjectNotFound, "no object %s", in.ObjectID)
	}
	data := query.NeighborsData{Object: query.ObjectRef{ObjectID: in.ObjectID, ObjectType: t, DisplayName: "name of " + in.ObjectID},
		Groups: []query.NeighborGroup{{LinkType: "CONTAINS", Meaning: "contains", Direction: "out", PeerType: "PhysicalServer", Count: 2}},
		Items: []query.NeighborItem{{LinkID: "lk_1", LinkType: "CONTAINS", Direction: "out", Step: 1, PeerObjectID: "ob_srv_00", PeerType: "PhysicalServer", PeerDisplayName: "s0", Grade: "fact", Basis: "configured"},
			{LinkID: "lk_2", LinkType: "CONTAINS", Direction: "out", Step: 1, PeerObjectID: "ob_srv_01", PeerType: "PhysicalServer", PeerDisplayName: "s1", Grade: "fact", Basis: "configured"}}}
	return query.Answer[query.NeighborsData]{Meta: envelopeOf(query.ResultComplete{Total: 2, Returned: 2}), Data: data}, nil
}

func (f *fakeReads) Reach(_ context.Context, who kgread.Who, in query.ReachInput) (query.Answer[query.ReachData], error) {
	var zero query.Answer[query.ReachData]
	f.mu.Lock()
	f.reach = append(f.reach, in)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err := f.check(who, in.KG); err != nil {
		return zero, err
	}
	items := f.reached
	rc := query.ResultComplete{Total: len(items), Returned: len(items), Truncated: f.truncated}
	return query.Answer[query.ReachData]{Meta: envelopeOf(rc), Data: query.ReachData{Object: query.ObjectRef{ObjectID: in.ObjectID, ObjectType: "Rack", DisplayName: "start"}, Items: items}}, nil
}

func (f *fakeReads) asked() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reach)
}

// testKGID is the id of the one KG of the test worlds (the first id the seeded generator gives) and testKGAlias the alias it answers to; the fake reads tell the KG as the
// engine does, by both.
const testKGID = "kg-63033b0ca389c35a"

var testKGAlias = "main"
