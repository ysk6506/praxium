package graph

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// groupWorld is a server with two groups inside it (each is PART_OF the server).
type groupWorld struct {
	u        *unit
	server   ObjectID
	a, b     ObjectID
	upserts  []ObjectUpsert
	links    []LinkUpsert
	memberOf model.LinkTypeID
}

func newGroupWorld(t *testing.T) *groupWorld {
	t.Helper()
	u := newUnit(t, nil, Options{})
	w := &groupWorld{u: u, memberOf: u.fx.linkID("MEMBER_OF")}
	srv := u.fx.Server("S1", "")
	w.server = u.fx.must(srv.id(u.fx))
	w.upserts = append(w.upserts, srv)
	mk := func(typ, name string) ObjectID {
		up := ObjectUpsert{Type: u.fx.typeID(typ), Name: name, Attrs: map[int]Attr{},
			Key: []KeyPart{{Kind: PartContext, Ref: "lt.part_of", Objects: []ObjectID{w.server}}, {Kind: PartProperty, Ref: "pr.common.name", Value: name}}}
		id := u.fx.must(up.id(u.fx))
		w.upserts = append(w.upserts, up)
		w.links = append(w.links, LinkUpsert{Type: u.fx.linkID("PART_OF"), Src: id, Dst: w.server, Grade: model.GradeFact, Basis: model.BasisConfigured})
		return id
	}
	w.a, w.b = mk("HaPair", "pair"), mk("QuorumGroup", "quorum")
	return w
}

func (w *groupWorld) member(src, dst ObjectID) LinkUpsert {
	return LinkUpsert{Type: w.memberOf, Src: src, Dst: dst, Grade: model.GradeFact, Basis: model.BasisConfigured}
}

// [REQ-422]
func TestGeneralRulesLetALinkPassWhereNoKnownCombinationFitsAndRefuseAGroupCycle(t *testing.T) {
	w := newGroupWorld(t)
	// Rule 1 (a server is a member of a group) and rule 2 (a group is a member of a group) pass, with no known combination.
	links := append(append([]LinkUpsert{}, w.links...), w.member(w.server, w.a), w.member(w.a, w.b))
	if _, err := w.u.a.Apply(w.u.ctx, w.u.kg.ID, w.u.lease, Batch{Kind: BatchSync, Objects: w.upserts, Links: links}); err != nil {
		t.Fatalf("links the general rules allow: %v", err)
	}
	// The group that holds the first may not be a member of it: a cycle, also through the links of an earlier batch.
	_, err := w.u.a.Apply(w.u.ctx, w.u.kg.ID, w.u.lease, Batch{Kind: BatchSync, Links: []LinkUpsert{w.member(w.b, w.a)}})
	wantCode(t, "a group cycle over the state", err, CodeBatchInvalid)
	// And within one batch.
	again := newGroupWorld(t)
	cyc := append(append([]LinkUpsert{}, again.links...), again.member(again.a, again.b), again.member(again.b, again.a))
	_, err = again.u.a.Apply(again.u.ctx, again.u.kg.ID, again.u.lease, Batch{Kind: BatchSync, Objects: again.upserts, Links: cyc})
	wantCode(t, "a group cycle in one batch", err, CodeBatchInvalid)
	// A link that no known combination and no rule allows is still refused.
	bad := newGroupWorld(t)
	rack := bad.u.fx.Rack(bad.u.fx.SiteID("X"), "r")
	site := bad.u.fx.Site("X", "")
	rid := bad.u.fx.must(rack.id(bad.u.fx))
	notGroup := LinkUpsert{Type: bad.memberOf, Src: bad.server, Dst: rid, Grade: model.GradeFact, Basis: model.BasisConfigured}
	_, err = bad.u.a.Apply(bad.u.ctx, bad.u.kg.ID, bad.u.lease, Batch{Kind: BatchSync, Objects: append(append([]ObjectUpsert{}, bad.upserts...), site, rack), Links: append(append([]LinkUpsert{}, bad.links...), notGroup)})
	if kernel.CodeOf(err) != CodeBindingMissing {
		t.Fatalf("a member of something that is no group: %v", err)
	}
}
