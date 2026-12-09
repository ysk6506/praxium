package ingestcheck_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The boundary between the intake of a source and the stages after it, read from what the packages really import (the contract of the
// architecture says the same, and its check keeps the contract and the code the same). The helpers of this file start with bnd.

const bndModule = "github.com/ysk6506/praxium/backend/internal/"

// bndConnectors are the packages that read a source: each knows the port of the intake (ingest) and what it needs to reach its source.
var bndConnectors = []string{"filesource", "httpsource", "pgsource", "xlsx"}

// bndLater are the packages of the stages after the intake: the computation, the KG, the service of the runs and the stores.
var bndLater = []string{"graph", "model", "ingestsvc", "pgingest", "pgstore", "memstore"}

// bndAdapters are the packages that hold the world outside the core: the connectors, the stores, the serving of REST and the like.
var bndAdapters = []string{"filesource", "httpsource", "pgsource", "xlsx", "pgingest", "pgstore", "memstore", "pgconn", "pgschema",
	"filejournal", "identityfile", "definitionsfile", "secretsfile", "httpapi", "mcpapi", "cli", "webui", "devload", "egress", "falkorsink"}

// bndImports gives the packages of this module that the files of a package import, from its files (or only the ones of its tests).
func bndImports(t *testing.T, pkg string, tests bool) []string {
	t.Helper()
	dir := filepath.Join("..", pkg)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") != tests {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if rest, ok := strings.CutPrefix(path, bndModule); ok {
				if first, _, _ := strings.Cut(rest, "/"); !slices.Contains(out, first) {
					out = append(out, first)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// [REQ-113]
func TestBndAConnectorKnowsThePortOfTheIntakeAndNothingOfTheStagesAfterItNotEvenInItsTests(t *testing.T) {
	for _, pkg := range bndConnectors {
		code := bndImports(t, pkg, false)
		if !slices.Contains(code, "ingest") {
			t.Errorf("the connector %s does not import the port of the intake: %v", pkg, code)
		}
		for _, tests := range []bool{false, true} {
			for _, later := range bndLater {
				if slices.Contains(bndImports(t, pkg, tests), later) {
					t.Errorf("the connector %s imports %s (tests: %v)", pkg, later, tests)
				}
			}
		}
	}
}

// [REQ-113]
func TestBndTheStagesOfTheComputationImportNoAdapterTheBytesOfASourceComeInAsPages(t *testing.T) {
	for _, imp := range bndImports(t, "ingest", false) {
		if slices.Contains(bndAdapters, imp) {
			t.Errorf("the computation (ingest) imports the adapter %s", imp)
		}
	}
}

// [REQ-414] [REQ-486]
func TestBndTheServiceOfTheRunsImportsNoAdapterAndNoConnectorIsImportedByTheServiceOrByRest(t *testing.T) {
	for _, imp := range bndImports(t, "ingestsvc", false) {
		if slices.Contains(bndAdapters, imp) {
			t.Errorf("the service of the runs imports the adapter %s", imp)
		}
	}
	if !slices.Contains(bndImports(t, "ingestsvc", true), "pgingest") {
		t.Error("the tests of the service of the runs do not use the store of the runs")
	}
	for _, pkg := range []string{"ingestsvc", "httpapi"} {
		for _, connector := range bndConnectors {
			if slices.Contains(bndImports(t, pkg, false), connector) {
				t.Errorf("%s imports the connector %s", pkg, connector)
			}
		}
	}
}
