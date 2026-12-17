package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

type fakeInfo struct{ err error }

func (f fakeInfo) Numbers(context.Context) (httpapi.ServerNumbers, error) {
	if f.err != nil {
		return httpapi.ServerNumbers{}, f.err
	}
	applied, stored := 22, 2
	return httpapi.ServerNumbers{Store: "postgres", Migrations: httpapi.NumberPair{Build: 22, Stored: &applied}, StorageFormat: httpapi.NumberPair{Build: 2, Stored: &stored},
		ComputationRules: 5, FalkorSchema: 1, Generator: 16, KGs: []httpapi.KGGenerator{{KG: "kg-1", Name: "main", Generator: 15, State: "ready"}}}, nil
}

func infoGet(t *testing.T, cfg func(*httpapi.Config), roles ...access.Role) (int, map[string]any) {
	t.Helper()
	r := newEvRig(t, cfg, roles...)
	resp, err := r.request(context.Background(), "/v1/server-info")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	return resp.StatusCode, unwrapError(body)
}

// [REQ-1197] GET /v1/server-info says the version numbers of the build and of the database, for operators and administrators.
func TestServerInfoSaysTheNumbersOfTheBuildAndOfTheDatabase(t *testing.T) {
	status, body := infoGet(t, func(c *httpapi.Config) { c.Info = fakeInfo{} }, access.RoleOperator)
	data, _ := body["data"].(map[string]any)
	if status != http.StatusOK || data["store"] != "postgres" || data["version"] != "test" {
		t.Fatalf("%d %v", status, body)
	}
	if m, _ := data["migrations"].(map[string]any); m["build"] != 22.0 || m["applied"] != 22.0 {
		t.Errorf("migrations: %v", data["migrations"])
	}
	if g, _ := data["query_schema_generator"].(map[string]any); g["build"] != 16.0 || len(g["kgs"].([]any)) != 1 {
		t.Errorf("generator: %v", data["query_schema_generator"])
	}
	if r, _ := data["computation_rules"].(map[string]any); r["build"] != 5.0 {
		t.Errorf("rules: %v", data["computation_rules"])
	}
	if f, _ := data["falkordb_schema"].(map[string]any); f["build"] != 1.0 {
		t.Errorf("falkordb: %v", data["falkordb_schema"])
	}
}

// [REQ-1197] A viewer does not read it; a server with no source of numbers says its version and no database; a database that cannot be read is 503.
func TestServerInfoIsForOperatorsAndSaysWhenItCannotRead(t *testing.T) {
	if status, _ := infoGet(t, func(c *httpapi.Config) { c.Info = fakeInfo{} }, access.RoleViewer); status != http.StatusForbidden {
		t.Errorf("a viewer: %d", status)
	}
	if status, _ := infoGet(t, func(c *httpapi.Config) { c.Info = fakeInfo{} }, access.RoleAdmin); status != http.StatusOK {
		t.Errorf("an administrator: %d", status)
	}
	status, body := infoGet(t, nil, access.RoleOperator)
	data, _ := body["data"].(map[string]any)
	if m, _ := data["migrations"].(map[string]any); status != http.StatusOK || data["store"] != "none" || m["applied"] != nil {
		t.Errorf("no source of numbers: %d %v", status, body)
	}
	status, body = infoGet(t, func(c *httpapi.Config) { c.Info = fakeInfo{err: errors.New("db down: secret-detail")} }, access.RoleOperator)
	if raw, _ := json.Marshal(body); status != http.StatusServiceUnavailable || body["code"] != "server.unavailable" || len(raw) == 0 || contains(string(raw), "secret-detail") {
		t.Errorf("a database that cannot be read: %d %v", status, body)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
