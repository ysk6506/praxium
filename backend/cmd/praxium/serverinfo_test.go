package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// [REQ-1197] A server on a PostgreSQL store says the numbers of its build and of its database at GET /v1/server-info: the migrations applied are those of the
// build, and each KG has the generator that made its query schema. A store with no database says the numbers of the build and no stored ones.
func TestServerInfoOfAServerOnPostgres(t *testing.T) {
	dsn, _ := hldMainKG(t, "serverinfo")
	_, _, _, endpoint := hldServe(t, dsn, "-dev-roles", "operator")
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, endpoint+"/v1/server-info", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var body struct {
		Data struct {
			Store      string `json:"store"`
			Migrations struct{ Build, Applied int }
			Format     struct{ Build, Stored int } `json:"storage_format"`
			Generator  struct {
				Build int `json:"build"`
				KGs   []struct {
					Name      string `json:"name"`
					Generator int    `json:"generator"`
				} `json:"kgs"`
			} `json:"query_schema_generator"`
			Rules struct{ Build int } `json:"computation_rules"`
		} `json:"data"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &body) != nil {
		t.Fatalf("%d %s", resp.StatusCode, raw)
	}
	built, _ := pgconn.MigrationsInBuild()
	d := body.Data
	if d.Store != "postgres" || d.Migrations.Build != built || d.Migrations.Applied != built || d.Format.Stored != pgconn.StorageFormat || d.Rules.Build == 0 {
		t.Errorf("the numbers: %s", raw)
	}
	if d.Generator.Build != pgschema.GeneratorVersion || len(d.Generator.KGs) != 1 || d.Generator.KGs[0].Name != "main" || d.Generator.KGs[0].Generator != pgschema.GeneratorVersion {
		t.Errorf("the generators: %s", raw)
	}
}

// [REQ-1197] Without a database the desk has the numbers of the build alone.
func TestServerInfoDeskWithoutADatabase(t *testing.T) {
	n, err := serverInfoFor("memory", struct{}{}).Numbers(context.Background())
	if err != nil || n.Store != "memory" || n.Migrations.Build == 0 || n.Migrations.Stored != nil || n.StorageFormat.Stored != nil || n.Generator != pgschema.GeneratorVersion {
		t.Fatalf("%+v %v", n, err)
	}
}
