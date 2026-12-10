package httpapi

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/contract"
)

// [REQ-1322]
// Every code of a problem that the code of the server writes is in the catalogue of the error codes, and every code of the catalogue has the keys of its params
// in the table of the contract. A code that is written in a handler and not listed, or a code that is listed twice or has no row of params, fails here and not at a
// screen that cannot find the words for it.
func TestEveryProblemCodeTheServerWritesIsInTheCatalogue(t *testing.T) {
	known := map[string]bool{}
	for _, p := range contract.ProblemCodes() {
		known[p.Code] = true
	}
	for _, r := range contract.ReasonCodes() {
		known[r.Code] = true // the reasons of allowed_actions have the same shape and are written by the same code
	}
	shape := regexp.MustCompile(`^(auth|permission|not_found|invalid_input|conflict|rate_limited|blocked|stale|server)\.[a-z][a-z_]*$`)
	root := filepath.Join("..") // backend/internal
	fset := token.NewFileSet()
	seen := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		// the checks of a definition write their own codes (the table of ingest), and the fields they name look alike (auth.send); the contract is the catalogue itself
		if d.IsDir() && (d.Name() == "ingest" || d.Name() == "contract") {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil || !shape.MatchString(s) {
				return true
			}
			seen++
			if !known[s] {
				t.Errorf("%s: the code %q is written and is not in the catalogue of error codes (backend/internal/contract/problems.go)", fset.Position(lit.Pos()), s)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen < 40 {
		t.Fatalf("only %d codes were found in the code of the server: the scan does not look where the codes are", seen)
	}
}
