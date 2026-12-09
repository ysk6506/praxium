package ingestcheck_test

import (
	"go/build"
	"os"
	"path/filepath"
	"regexp"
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

// bndImports gives the packages of this module that a package imports in its files, or in the files of its tests.
func bndImports(t *testing.T, pkg string, tests bool) []string {
	t.Helper()
	info, err := build.ImportDir(filepath.Join("..", pkg), 0)
	if err != nil {
		t.Fatal(err)
	}
	paths := info.Imports
	if tests {
		paths = append(slices.Clone(info.TestImports), info.XTestImports...)
	}
	var out []string
	for _, path := range paths {
		if rest, ok := strings.CutPrefix(path, bndModule); ok {
			if first, _, _ := strings.Cut(rest, "/"); !slices.Contains(out, first) {
				out = append(out, first)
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

// bndSource gives the text of the Go files of a package that are no tests.
func bndSource(t *testing.T, pkg string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", pkg, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no files of %s: %v", pkg, err)
	}
	out := map[string]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.Base(f)] = string(raw)
	}
	return out
}

// [REQ-442] The assembly of a connector has no port that decrypts: the connectors, the service of the runs and REST know the secrets only by the port that
// opens one for one use (secrets.Opener) and by the wrapped values it gives, and no code of theirs makes the service of the secrets or reads the master key.
func TestBndNoConnectorAndNoServiceHasThePortThatDecryptsASecret(t *testing.T) {
	banned := []string{"secrets.Service", "secrets.New(", "MasterKey", "secrets.Writer", "secrets.Store", "secretsfile"}
	for _, pkg := range []string{"httpsource", "pgsource", "filesource", "ingestsvc", "httpapi", "ingest", "pgingest"} {
		for name, text := range bndSource(t, pkg) {
			for _, word := range banned {
				if strings.Contains(text, word) {
					t.Errorf("%s/%s has %q: a connector reads a secret by the port that opens it for one use and nothing else", pkg, name, word)
				}
			}
		}
	}
	for _, pkg := range []string{"httpsource", "pgsource"} {
		if !slices.Contains(bndImports(t, pkg, false), "secrets") {
			t.Errorf("%s does not import the secrets unit it opens its secret by", pkg)
		}
	}
}

// [REQ-486] A connector has no method that writes to its source: no exported method of the readers has the name of a write.
func TestBndNoReaderOfASourceHasAMethodThatWrites(t *testing.T) {
	method := regexp.MustCompile(`(?m)^func \([a-z]+ \*?[A-Za-z]+\) (Write|Put|Delete|Update|Insert|Exec|Send|Post|Set)[A-Za-z]*\(`)
	for _, pkg := range []string{"filesource", "httpsource", "pgsource"} {
		for name, text := range bndSource(t, pkg) {
			if m := method.FindString(text); m != "" {
				t.Errorf("%s/%s has %q: the port of a source has no way to write to it", pkg, name, m)
			}
		}
	}
}
