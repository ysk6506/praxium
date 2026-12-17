package mcpapi

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// kg_duplicates (ADR-0242) asks the use cases the REST routes ask. The ids and the names in the tests are made up.

func (w *readWorld) withDuplicates(t *testing.T) (first, second string) {
	t.Helper()
	ctx := context.Background()
	kgs, err := w.svc.KGs.ListKGs(ctx)
	if err != nil || len(kgs) == 0 {
		t.Fatalf("%v %d", err, len(kgs))
	}
	mem := duplicates.NewMemStore()
	w.svc.Duplicates = mem
	server, _ := w.svc.Registry.ObjectTypeByName("PhysicalServer")
	mk := func(a, b string, score float64) duplicates.Candidate {
		x, _ := kernel.ParseID[graph.ObjectKind](a)
		y, _ := kernel.ParseID[graph.ObjectKind](b)
		return duplicates.Candidate{ID: duplicates.CandidateID(server.ID.String(), x, y), Type: server.ID.String(), A: x, B: y, Verdict: model.VerdictPossiblySame, Score: score,
			Evidence: []duplicates.Evidence{{Name: "management_address", ValueHash: "h1"}}, State: duplicates.StateOpen, FirstSeq: 1, LastSeq: 1}
	}
	one, two := mk("ob_srv_00", "ob_srv_01", 0.9), mk("ob_srv_02", "ob_srv_03", 0.5)
	for _, c := range []duplicates.Candidate{one, two} {
		if err := mem.Upsert(ctx, kgs[0].ID, c); err != nil {
			t.Fatal(err)
		}
	}
	return one.ID, two.ID
}

// [REQ-1702]
// kg_duplicates lists the candidates the likeliest first in meta, next, data, goes on by its cursor, reads one with both objects, and refuses what is not asked right.
func TestKGDuplicatesListsAndReadsCandidates(t *testing.T) {
	w := newReadWorld(t)
	first, second := w.withDuplicates(t)
	rg := readRig(t, w)
	sc, isErr, text := callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg"})
	if isErr {
		t.Fatalf("an error: %s", text)
	}
	if i, j, k := strings.Index(text, `"meta"`), strings.Index(text, `"next"`), strings.Index(text, `"data"`); !(0 < i && i < j && j < k) {
		t.Errorf("the order of meta, next, data: %d %d %d", i, j, k)
	}
	meta := sc["meta"].(map[string]any)
	items := dataItems(t, sc)
	if len(items) != 2 || items[0].(map[string]any)["candidate_id"] != first || meta["total"] != float64(2) || meta["result_complete"] != true || meta["next_cursor"] != nil {
		t.Fatalf("meta %v items %v", meta, items)
	}
	page, _, _ := callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg", "limit": 1})
	cur, _ := page["meta"].(map[string]any)["next_cursor"].(string)
	if cur == "" || page["meta"].(map[string]any)["result_complete"] != false {
		t.Fatalf("the first page has a cursor: %v", page["meta"])
	}
	rest, _, _ := callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg", "limit": 1, "cursor": cur})
	if got := dataItems(t, rest); len(got) != 1 || got[0].(map[string]any)["candidate_id"] != second {
		t.Fatalf("the second page: %v", rest)
	}
	one, isErr, text := callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg", "candidate_id": first})
	cand, _ := one["data"].(map[string]any) // one candidate is the data itself, as REST gives it
	if isErr || cand == nil || len(cand["objects"].([]any)) != 2 || cand["objects"].([]any)[0].(map[string]any)["attributes"] == nil {
		t.Fatalf("one candidate with its objects: %v %s", isErr, text)
	}
	if got, _, _ := callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg", "min_score": 0.8}); len(dataItems(t, got)) != 1 {
		t.Fatalf("min_score: %v", got)
	}
	for name, args := range map[string]map[string]any{"unknown": {"colour": "red"}, "big limit": {"limit": 51}, "bad score": {"min_score": 2}, "bad cursor": {"cursor": "x!"}, "bad detail": {"detail": "huge"}} {
		args["kg"] = "main-kg"
		if _, isErr, text := callTool(t, rg, "kg_duplicates", args); !isErr || !strings.HasPrefix(errorCode(t, text), "invalid_input") {
			t.Errorf("%s: %v %s", name, isErr, text)
		}
	}
	if _, isErr, text := callTool(t, rg, "kg_duplicates", map[string]any{"kg": "main-kg", "candidate_id": "dc-none"}); !isErr || errorCode(t, text) != "not_found.resource" {
		t.Errorf("a candidate that is not there: %v %s", isErr, text)
	}
}

// [REQ-1702]
// A server that keeps no candidates answers server.unavailable.
func TestKGDuplicatesWithoutACandidateBookIsUnavailable(t *testing.T) {
	w := newReadWorld(t)
	if _, isErr, text := callTool(t, readRig(t, w), "kg_duplicates", map[string]any{"kg": "main-kg"}); !isErr || errorCode(t, text) != "server.unavailable" {
		t.Fatalf("%v %s", isErr, text)
	}
}
