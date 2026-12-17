package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// ADR-0253 decision 4: every answer that names a KG gives its id as `kg` and its alias as `kg_alias` (the text "main" for the production KG, null for any other), in
// data and in meta, and the same whether the caller named the KG by its alias or by its id. No answer repeats what the request said.

// kgNames walks an answer and says where a KG is named without its alias, or by the word the request used instead of the id.
func kgNames(path string, node any, wrong *[]string, seen *int) {
	switch v := node.(type) {
	case map[string]any:
		for key, child := range v {
			if key == "kg" || strings.HasSuffix(key, "_kg") {
				if id, ok := child.(string); ok {
					*seen++
					alias := "kg_alias"
					if key != "kg" {
						alias = key + "_alias"
					}
					if _, has := v[alias]; !has {
						*wrong = append(*wrong, path+"/"+key+" has no "+alias)
					}
					if id == "main" {
						*wrong = append(*wrong, path+"/"+key+" is the alias, not the id")
					}
				}
			}
			kgNames(path+"/"+key, child, wrong, seen)
		}
	case []any:
		for i, child := range v {
			kgNames(path+"/"+pos(i), child, wrong, seen)
		}
	}
}

func pos(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// withoutVolatile takes out what differs from one call to the next whatever the KG was named by.
func withoutVolatile(node any) any {
	switch v := node.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range v {
			if k == "trace_id" || k == "etag" {
				continue
			}
			out[k] = withoutVolatile(child)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, child := range v {
			out[i] = withoutVolatile(child)
		}
		return out
	}
	return node
}

// [REQ-1863]
func TestEveryAnswerNamesTheKGByIDAndAliasWhateverTheCallerCalledIt(t *testing.T) {
	world := newSampleHarness(t, access.RoleViewer, access.RoleOperator, access.RoleEditor, access.RoleAdmin, access.RoleAuditor)
	var id string
	{
		r := world.send(sample{method: http.MethodGet, target: "/v1/kgs/main"}, true)
		one, _ := r.json(t)["data"].(map[string]any)
		id, _ = one["id"].(string)
		if r.status != http.StatusOK || id == "" || id == "main" || one["alias"] != "main" {
			t.Fatalf("the KG of the world: %d %s", r.status, r.body)
		}
	}
	named, compared := 0, 0
	routes := map[string]bool{}
	for _, op := range derivedOperations(t) {
		if !op.Safe || op.Path == "/v1/contract" { // the contract's own examples are not answers
			continue
		}
		smp, err := sampleOf(op)
		if err != nil {
			t.Fatal(err)
		}
		r := world.send(smp, true)
		if r.status != http.StatusOK {
			continue
		}
		var body any
		if json.Unmarshal(r.body, &body) != nil {
			continue
		}
		var wrong []string
		seen := 0
		kgNames("", body, &wrong, &seen)
		if len(wrong) > 0 {
			t.Errorf("%s %s names the KG badly: %s", op.Method, op.Path, strings.Join(wrong, "; "))
		}
		if seen > 0 {
			routes[op.Method+" "+op.Path] = true
		}
		named += seen
		// the same call with the id in the path gives the same answer
		if strings.Contains(smp.target, "/v1/kgs/main/") || strings.HasSuffix(smp.target, "/v1/kgs/main") {
			byID := smp
			byID.target = strings.Replace(smp.target, "/v1/kgs/main", "/v1/kgs/"+id, 1)
			again := world.send(byID, true)
			var other any
			if again.status != r.status || json.Unmarshal(again.body, &other) != nil {
				t.Errorf("%s %s by the id: %d, by the alias: %d", op.Method, op.Path, again.status, r.status)
				continue
			}
			a, _ := json.Marshal(withoutVolatile(body))
			b, _ := json.Marshal(withoutVolatile(other))
			if string(a) != string(b) {
				t.Errorf("%s %s answers differently when the KG is named by its id:\n alias: %s\n id:    %s", op.Method, op.Path, a, b)
			}
			compared++
		}
	}
	if named == 0 || compared == 0 {
		t.Fatalf("the sweep reached no answer that names a KG (%d names, %d calls compared)", named, compared)
	}
	var list []string
	for k := range routes {
		list = append(list, k)
	}
	sort.Strings(list)
	t.Logf("%d KG names in %d answers, %d calls compared: %s", named, len(list), compared, strings.Join(list, ", "))
}

// [REQ-1863]
// The contract says it too: a property of an answer that names a KG has the alias beside it. The grants and the Me answer give the selector the grant was written with
// (a list of what the grant covers), which is not an answer about a KG, so they are left out.
func TestTheContractDeclaresTheAliasBesideEveryKGOfAnAnswer(t *testing.T) {
	var wrong []string
	var walk func(path string, node any, seen map[string]bool)
	walk = func(path string, node any, seen map[string]bool) {
		switch v := node.(type) {
		case map[string]any:
			if ref, ok := v["$ref"].(string); ok {
				if seen[ref] {
					return
				}
				seen = copySeen(seen)
				seen[ref] = true
				cur := any(cachedTree())
				for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
					m, _ := cur.(map[string]any)
					cur = m[part]
				}
				walk(path+"->"+ref[strings.LastIndex(ref, "/")+1:], cur, seen)
				return
			}
			props, _ := v["properties"].(map[string]any)
			for name, raw := range props {
				child, _ := raw.(map[string]any)
				if (name == "kg" || strings.HasSuffix(name, "_kg")) && child["type"] == "string" {
					alias := "kg_alias"
					if name != "kg" {
						alias = name + "_alias"
					}
					if _, has := props[alias]; !has {
						wrong = append(wrong, path+"/"+name)
					}
				}
			}
			for key, child := range v {
				walk(path+"/"+key, child, seen)
			}
		case []any:
			for i, child := range v {
				walk(path+"/"+pos(i), child, seen)
			}
		}
	}
	checked := 0
	for _, op := range derivedOperations(t) {
		responses, _ := cachedOperation(op)["responses"].(map[string]any)
		for status, raw := range responses {
			if status[0] != '2' {
				continue
			}
			checked++
			walk(op.Method+" "+op.Path+" "+status, raw, map[string]bool{})
		}
	}
	sort.Strings(wrong)
	// the same schema reached by many routes is told once
	uniq := wrong[:0]
	for i, w := range wrong {
		if i == 0 || w[strings.Index(w, "->"):] != wrong[i-1][strings.Index(wrong[i-1], "->"):] {
			uniq = append(uniq, w)
		}
	}
	for _, w := range uniq {
		t.Errorf("an answer names a KG with no alias beside it: %s", w)
	}
	if checked == 0 {
		t.Fatal("no response of the contract was checked")
	}
}

func copySeen(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// mainKGSource is the KG source of a test server that has no store of its own: the one production KG, which answers to the alias main, so that an answer that names it
// gives its id and its alias as a real server does.
func mainKGSource(t *testing.T, reg *model.Registry) httpapi.KGSource {
	t.Helper()
	store := graph.NewScratchStore()
	if _, err := graph.NewTestKG(context.Background(), store, reg, kernel.NewSequentialIDs(), kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)),
		graph.KGSpec{Name: "main-kg", Role: graph.RoleProduction}); err != nil {
		t.Fatal(err)
	}
	return store
}
