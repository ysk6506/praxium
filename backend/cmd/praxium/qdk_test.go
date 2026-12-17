package main

import (
	"bytes"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The tests of the queries that people write in the server (ADR-0186). Every helper they add starts with qdk.

// [REQ-586] [REQ-592] The flags of the queries are refused before anything is opened when they cannot work.
func TestQdkTheFlagsOfTheQueriesAreChecked(t *testing.T) {
	good := dsnFile(t, "host=/nonexistent-socket-dir user=u dbname=x sslmode=disable connect_timeout=2")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"queries need the PostgreSQL store", []string{"-queries"}, "-queries needs -store postgres"},
		{"hardening belongs to the queries", []string{"-store", "postgres", "-store-dsn-file", good, "-queries-harden"}, "-queries-harden belongs to -queries"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, listeners, stop := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
			defer stop()
			var stderr bytes.Buffer
			args := append([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token"}, tt.args...)
			d.env.ReadFile = func(path string) ([]byte, error) {
				if path == "/dev-token" {
					return []byte(fakeToken), nil
				}
				return os.ReadFile(path)
			}
			if code := execute(args, &bytes.Buffer{}, &stderr, d); code != exitFailure || !strings.Contains(stderr.String(), tt.want) {
				t.Fatalf("code %d, stderr %q, want it to mention %q", code, stderr.String(), tt.want)
			}
			select {
			case <-listeners:
				t.Fatal("the server listened")
			default:
			}
		})
	}
}

// [REQ-592] [REQ-593] [REQ-595] [REQ-624] A server started with -queries -queries-harden answers the free-form query and keeps, checks, runs and plans a
// saved query on a KG that is not there; one started without -queries says that it does not serve queries.
func TestQdkAServerWithQueriesAnswersThemAndOneWithoutSaysSo(t *testing.T) {
	off := gsdServe(t, pgstore.NewTestDatabase(t))
	var seen []string
	if code, out := off.gsdCall(t, &seen, "POST", "/v1/kgs/main/queries:run", `{"sql":"SELECT 1 AS n"}`, ""); code != http.StatusServiceUnavailable {
		t.Fatalf("a server without -queries: %d %v", code, out)
	}

	s := gsdServe(t, pgstore.NewTestDatabase(t), "-dev-roles", "admin,operator,editor", "-queries", "-queries-harden")
	call := func(method, path, body string) (int, map[string]any) {
		key := ""
		if method == http.MethodPost {
			key = "key-qdk-" + strconv.Itoa(len(seen)) + "-" + strconv.Itoa(len(path))
		}
		return s.gsdCall(t, &seen, method, path, body, key)
	}

	// a fresh server has no KG yet: the wiring shows in what the routes say of the KG that is not there (the runs on a real KG are in the tests of
	// the packages of the executor and of the saved queries, which build one)
	if code, out := call("POST", "/v1/kgs/main/queries:run", `{"sql":"SELECT 1 AS n"}`); code != http.StatusNotFound || out["code"] != "not_found.resource" {
		t.Fatalf("a free-form query on a KG that is not there: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/kgs/main/queries:explain", `{"sql":"SELECT 1 AS n"}`); code != http.StatusNotFound {
		t.Fatalf("the plan on a KG that is not there: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/kgs/main/queries:run", `{"sql":""}`); code != http.StatusUnprocessableEntity && code != http.StatusBadRequest {
		t.Fatalf("an empty statement is a wrong field: %d %v", code, out)
	}
	if code, out := call("GET", "/v1/saved-queries", ""); code != http.StatusOK || len(gsdData(out)) != 0 && out["data"] == nil {
		t.Fatalf("the list: %d %v", code, out)
	}
	def := `{"id":"one-plus","title":"One plus","description":"Adds a number to one.","sql":"SELECT 1 + :x AS total","params":[{"name":"x","type":"integer","required":true}]}`
	if code, out := call("POST", "/v1/saved-queries:validate", def); code != http.StatusOK || gsdData(out)["valid"] != false {
		t.Fatalf("the check of a query against a KG that is not there: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/saved-queries", def); code != http.StatusUnprocessableEntity {
		t.Fatalf("a query is not saved when it cannot be prepared: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/saved-queries:validate", ``); code != http.StatusOK || gsdData(out)["valid"] != false {
		t.Fatalf("an empty body is a definition that lacks its fields: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/saved-queries:recheck", ``); code != http.StatusOK || gsdData(out)["checked"] != float64(0) {
		t.Fatalf("the recheck: %d %v", code, out)
	}
	if code, out := call("POST", "/v1/kgs/main/saved-queries/one-plus:run", `{"params":{"x":41}}`); code != http.StatusNotFound {
		t.Fatalf("a query that is not saved: %d %v", code, out)
	}
	for _, text := range seen {
		if strings.Contains(text, "hunter2") {
			t.Fatal("an answer shows a secret")
		}
	}
}
