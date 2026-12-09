package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/query"
)

// The routes of the built-in reads over a reader that stands for the executor of the queries (ADR-0198): what a call asks of the reader, and how the
// route answers what the reader refuses. The reader itself, over PostgreSQL, is tested in internal/kgsql.

type scriptedReads struct {
	who     []kgread.Who
	reach   []query.ReachInput
	find    []query.FindInput
	refusal error
}

func (s *scriptedReads) Find(_ context.Context, w kgread.Who, in query.FindInput) (query.Answer[query.FindData], error) {
	s.who, s.find = append(s.who, w), append(s.find, in)
	return query.Answer[query.FindData]{Data: query.FindData{Items: []query.FindItem{}}, Meta: query.Envelope{AsOf: query.AsOf{KGID: in.KG, Generation: 1, ChangeSeq: 7, Pinned: in.ChangeSeq != nil}}}, s.refusal
}

func (s *scriptedReads) Get(context.Context, kgread.Who, query.GetInput) (query.Answer[query.GetData], error) {
	return query.Answer[query.GetData]{}, s.refusal
}

func (s *scriptedReads) Neighbors(context.Context, kgread.Who, query.NeighborsInput) (query.Answer[query.NeighborsData], error) {
	return query.Answer[query.NeighborsData]{}, s.refusal
}

func (s *scriptedReads) Reach(_ context.Context, w kgread.Who, in query.ReachInput) (query.Answer[query.ReachData], error) {
	s.who, s.reach = append(s.who, w), append(s.reach, in)
	if s.refusal != nil {
		return query.Answer[query.ReachData]{}, s.refusal
	}
	return query.Answer[query.ReachData]{
		Data: query.ReachData{Object: query.ObjectRef{ObjectID: in.ObjectID, ObjectType: "Rack", DisplayName: "R"}, Items: []query.ReachItem{{ObjectID: "obj_" + strings.Repeat("a", 32), ObjectType: "Site", DisplayName: "S", Depth: 1}}},
		Meta: query.Envelope{AsOf: query.AsOf{KGID: in.KG, Generation: 1, ChangeSeq: 7}},
	}, nil
}

// [REQ-589] [REQ-231] [REQ-129] [REQ-237]
// The reachable set is asked under the path of a KG: the input reaches the reader as it was written, with the point and the generation the call pins,
// and the answer fits the contract. A reader that refuses with a changed generation is a conflict, and one that refuses a point it has not got is told.
func TestReadsTheReachableSetIsAskedOfTheReaderWithItsPin(t *testing.T) {
	reads := &scriptedReads{}
	w := buildKGWorld(t, kgOptions{reads: reads})
	rack := sampleRackID
	r := w.post("/v1/kgs/main/queries:reach", `{"object_id":"`+rack+`","link_types":["LOCATED_IN"],"direction":"out","max_depth":2,"change_seq":5,"generation":1}`)
	if r.status != http.StatusOK {
		t.Fatalf("reach: %d %s", r.status, r.body)
	}
	got := reads.reach[0]
	if got.ObjectID != rack || got.LinkTypes[0] != "LOCATED_IN" || got.MaxDepth != 2 || got.ChangeSeq == nil || *got.ChangeSeq != 5 || got.Generation != 1 {
		t.Errorf("what the reader was asked: %+v", got)
	}
	if reads.who[0].Agent || reads.who[0].Account == "" {
		t.Errorf("who asked: %+v", reads.who[0])
	}
	if r = w.post("/v1/kgs/main/queries:reach", `{"link_types":["LOCATED_IN"]}`); r.status != http.StatusUnprocessableEntity || r.code(t) != "invalid_input.field_required" {
		t.Errorf("reach without an object: %d %s", r.status, r.body)
	}
	reads.refusal = kernel.Errorf(graph.CodeGenerationChanged, "the KG is at generation 2")
	if r = w.post("/v1/kgs/main/queries:find", `{"generation":1}`); r.status != http.StatusConflict || r.code(t) != "conflict.generation_changed" {
		t.Errorf("a changed generation: %d %s", r.status, r.body)
	}
}

// [REQ-589]
// The description of the model is read under the path of a KG, which has to be there, and it names the KG and the generation it was asked under.
func TestReadsTheSchemaIsDescribedUnderTheKGPath(t *testing.T) {
	w := buildKGWorld(t, kgOptions{reads: &scriptedReads{}})
	r := w.get("/v1/kgs/main/schema?name=Rack")
	if r.status != http.StatusOK || !strings.Contains(string(r.body), `"detail"`) || !strings.Contains(string(r.body), `"generation":1`) {
		t.Fatalf("a description: %d %s", r.status, r.body)
	}
	if r = w.get("/v1/kgs/kg-nope/schema"); r.status != http.StatusNotFound {
		t.Errorf("a KG that is not there: %d %s", r.status, r.body)
	}
	if r = w.get("/v1/kgs/main/schema?full=maybe"); r.status != http.StatusBadRequest && r.status != http.StatusUnprocessableEntity {
		t.Errorf("a bad flag: %d %s", r.status, r.body)
	}
}

// [REQ-244]
// The links of an object come in a shape a drawing needs: with shape=items the answer of neighbors is the list of the edges, each with its id, its
// direction, its type and the object at its far end, so that the nodes and the edges of a picture are the object and its peers and the items.
func TestReadsTheNeighborsOfAnObjectCanBeDrawnAsNodesAndEdges(t *testing.T) {
	w := newKGHarness(t)
	r := w.post("/v1/kgs/main/queries:neighbors", `{"object_id":"`+sampleRackID+`","direction":"both","max_steps":2,"shape":"items"}`)
	if r.status != http.StatusOK {
		t.Fatalf("neighbors: %d %s", r.status, r.body)
	}
	items, _ := irData(t, r)["items"].([]any)
	if len(items) < 2 {
		t.Fatalf("the rack has %d links in two steps", len(items))
	}
	nodes, edges := map[string]bool{sampleRackID: true}, map[string]bool{}
	for _, raw := range items {
		it := raw.(map[string]any)
		for _, k := range []string{"link_id", "link_type", "direction", "peer_object_id", "peer_type", "peer_display_name", "step"} {
			if it[k] == nil {
				t.Fatalf("an edge without %s: %v", k, it)
			}
		}
		nodes[it["peer_object_id"].(string)], edges[it["link_id"].(string)] = true, true
	}
	if len(nodes) < 3 || len(edges) != len(items) {
		t.Errorf("%d nodes, %d distinct edges for %d items", len(nodes), len(edges), len(items))
	}
}
