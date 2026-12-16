package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// The scan of the DB calls (REQ-556, REQ-1684, ADR-0247): no call of the product reaches PostgreSQL without a time limit. Its judgement is
// dbCallViolations, which takes parsed files and says what is wrong with them; the scan of the real files and the test of the scan itself (a file with
// a call that is not allowed) use that same function.
//
// What it holds: a connection is opened by pgconn (the dialer with keepalive and TCP_USER_TIMEOUT, the connect timeout, the limits of the roles), or by
// pgsource for the databases the sources read, and by no one else; no call is made without a context; and a transaction is begun only where the limits of
// a role are set inside it (pgconn.Pool.Tx, the free-form queries, the reads of a source).

// dbOpenAllowed are the folders (under internal) that may open a connection.
var dbOpenAllowed = []string{"pgconn", "pgsource"}

// dbBeginAllowed are the folders that may begin a transaction themselves, and why: pgconn sets the limits of the role in Pool.Tx; queryexec sets
// statement_timeout, transaction_timeout, idle_in_transaction_session_timeout and lock_timeout in the transaction of every query it runs; pgsource does the
// same for a read of a source (limitsSQL).
var dbBeginAllowed = []string{"pgconn", "queryexec", "pgsource"}

// dbNoContext are the methods of database/sql that take no context.
var dbNoContext = map[string]bool{"Query": true, "QueryRow": true, "Exec": true, "Prepare": true, "Begin": true, "Ping": true}

// dbFile is a parsed file of the product and the folder (under internal, or "cmd") it is in.
type dbFile struct {
	folder, name string
	ast          *ast.File
}

func dbCallViolations(fset *token.FileSet, files []dbFile) []string {
	var out []string
	for _, f := range files {
		usesSQL := false
		for _, imp := range f.ast.Imports {
			if p := strings.Trim(imp.Path.Value, `"`); p == "database/sql" || p == "github.com/lib/pq" {
				usesSQL = true
			}
		}
		if !usesSQL {
			continue
		}
		ast.Inspect(f.ast, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			where := fset.Position(call.Pos()).String()
			switch name := sel.Sel.Name; {
			case (name == "Open" || name == "OpenDB") && dbtIsIdent(sel.X, "sql"):
				if !dbtHas(dbOpenAllowed, f.folder) {
					out = append(out, where+": sql."+name+" opens a connection outside pgconn and pgsource")
				}
			case dbNoContext[name] && !dbtFirstArgIsContext(call):
				out = append(out, where+": "+name+" takes no context, so no time limit (use "+name+"Context)")
			case name == "BeginTx" || name == "Begin":
				if !dbtHas(dbBeginAllowed, f.folder) {
					out = append(out, where+": "+name+" begins a transaction outside Pool.Tx and the callers that set their own limits")
				}
			}
			return true
		})
	}
	return out
}

func dbtIsIdent(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name == name
}

func dbtHas(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// firstArgIsContext says whether the first argument of a call is a context, by its spelling: ctx, a name that ends in Ctx or Context, or a call of
// the context package. database/sql's methods that take no context take a query text first.
func dbtFirstArgIsContext(call *ast.CallExpr) bool {
	if len(call.Args) == 0 {
		return false
	}
	text := dbtExprText(call.Args[0])
	return text == "ctx" || strings.HasSuffix(text, "ctx") || strings.HasSuffix(text, "Ctx") || strings.HasSuffix(text, "Context") || strings.HasPrefix(text, "context.")
}

func dbtExprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return dbtExprText(x.X) + "." + x.Sel.Name
	case *ast.CallExpr:
		return dbtExprText(x.Fun)
	}
	return ""
}

// dbProductFiles parses the files of the product (not the tests) under internal and cmd.
func dbProductFiles(t *testing.T) (*token.FileSet, []dbFile) {
	t.Helper()
	fset := token.NewFileSet()
	var files []dbFile
	for _, root := range []string{"../../internal", "."} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			folder := "cmd"
			if root != "." {
				rel, _ := filepath.Rel(root, path)
				folder = strings.Split(filepath.ToSlash(rel), "/")[0]
			}
			files = append(files, dbFile{folder: folder, name: path, ast: f})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(files) < 200 {
		t.Fatalf("only %d source files were read", len(files))
	}
	return fset, files
}

// [REQ-556] [REQ-1684]
func TestDbtNoCallOfTheProductReachesPostgreSQLWithoutATimeLimit(t *testing.T) {
	fset, files := dbProductFiles(t)
	if bad := dbCallViolations(fset, files); len(bad) > 0 {
		t.Errorf("DB calls without a time limit:\n%s", strings.Join(bad, "\n"))
	}
}

// [REQ-556] [REQ-1684]
// The scan sees a connection opened outside the allowed folders, a call without a context and a transaction begun where no limit is set, and lets the
// allowed ones and the calls with a context through.
func TestDbtTheScanFindsTheCallsThatHaveNoTimeLimit(t *testing.T) {
	src := `package x
import ("context"; "database/sql")
func f(ctx context.Context, db *sql.DB) {
	d, _ := sql.Open("postgres", "")
	d.QueryRow("select 1")
	d.Exec("select 1")
	db.Begin()
	db.BeginTx(ctx, nil)
	db.QueryRowContext(ctx, "select 1")
	db.Ping()
}
func g(cctx context.Context, db *sql.DB) { db.Query(cctx, "x"); db.QueryRow(context.Background(), "x") }
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	bad := dbCallViolations(fset, []dbFile{{folder: "somewhere", name: "x.go", ast: f}})
	if len(bad) != 6 {
		t.Fatalf("%d violations: %v", len(bad), bad)
	}
	for _, want := range []string{"sql.Open", "QueryRow takes no context", "Exec takes no context", "Begin takes no context", "Ping takes no context", "BeginTx begins"} {
		found := false
		for _, b := range bad {
			found = found || strings.Contains(b, want)
		}
		if !found {
			t.Errorf("no violation says %q: %v", want, bad)
		}
	}
	if ok := dbCallViolations(fset, []dbFile{{folder: "pgconn", name: "x.go", ast: f}}); len(ok) != 4 {
		t.Errorf("in pgconn the open and the begin are allowed, the others are not: %v", ok)
	}
}
