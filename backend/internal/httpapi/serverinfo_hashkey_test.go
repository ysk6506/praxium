package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

type legacyInfo struct{ fakeInfo }

func (legacyInfo) Numbers(context.Context) (httpapi.ServerNumbers, error) {
	return httpapi.ServerNumbers{Store: "postgres", KGs: []httpapi.KGGenerator{
		{KG: "kg-1", Name: "main", LegacyHashKey: true}, {KG: "kg-2", Name: "other"},
	}}, nil
}

// [REQ-1601] [REQ-1605] GET /v1/server-info lists the KGs that are hashed with the fixed key of the first generation, by id, alias and name only, and an empty list when there is none.
func TestServerInfoListsTheKGsHashedWithTheFixedKey(t *testing.T) {
	status, body := infoGet(t, func(c *httpapi.Config) { c.Info = legacyInfo{} }, access.RoleOperator)
	data, _ := body["data"].(map[string]any)
	h, _ := data["ingest_hash_key"].(map[string]any)
	list, _ := h["legacy_kgs"].([]any)
	if status != http.StatusOK || len(list) != 1 {
		t.Fatalf("%d %v", status, body)
	}
	if k, _ := list[0].(map[string]any); k["kg"] != "kg-1" || k["name"] != "main" || len(k) != 3 { // ADR-0253: the id and the alias beside the name
		t.Errorf("the entry: %v", list[0])
	}
	_, body = infoGet(t, func(c *httpapi.Config) { c.Info = fakeInfo{} }, access.RoleOperator)
	data, _ = body["data"].(map[string]any)
	h, _ = data["ingest_hash_key"].(map[string]any)
	if list, ok := h["legacy_kgs"].([]any); !ok || len(list) != 0 {
		t.Errorf("no KG: %v", h)
	}
}
