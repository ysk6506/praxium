package defkinds

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
)

// The descriptions of the fields of a document are the comments of the Go type that reads it, so the sentence a person writes next to a
// field is the one the contract says (REQ-1270). They are read from the source of the packages when the schemas are made (the command
// `praxium contract defschemas` and the test that holds the committed schemas to the code); a program that runs without the source makes
// no schema and needs none.

type pkgDocs struct {
	types  map[string]string
	fields map[string]string // "Type.Field"
}

var (
	docsMu    sync.Mutex
	docsCache = map[string]*pkgDocs{}
)

const modulePrefix = "github.com/ysk6506/praxium/backend/"

// backendRoot is the folder of the module, found from the place this file was built from.
func backendRoot() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// docsOf reads the comments of the types of a package of the module.
func docsOf(pkgPath string) *pkgDocs {
	docsMu.Lock()
	defer docsMu.Unlock()
	if d, ok := docsCache[pkgPath]; ok {
		return d
	}
	d := &pkgDocs{types: map[string]string{}, fields: map[string]string{}}
	docsCache[pkgPath] = d
	root, rel, ok := backendRoot(), strings.TrimPrefix(pkgPath, modulePrefix), strings.HasPrefix(pkgPath, modulePrefix)
	if root == "" || !ok {
		return d
	}
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, filepath.Join(root, filepath.FromSlash(rel)), func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, parser.ParseComments)
	if err != nil {
		return d
	}
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			for _, decl := range f.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.TYPE {
					continue
				}
				for _, spec := range gen.Specs {
					ts := spec.(*ast.TypeSpec)
					doc := ts.Doc
					if doc == nil && len(gen.Specs) == 1 {
						doc = gen.Doc
					}
					d.types[ts.Name.Name] = clean(doc)
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					for _, field := range st.Fields.List {
						text := clean(field.Doc)
						if text == "" {
							text = clean(field.Comment)
						}
						for _, name := range field.Names {
							d.fields[ts.Name.Name+"."+name.Name] = text
						}
					}
				}
			}
		}
	}
	return d
}

// clean makes the text of a comment one line of prose.
func clean(g *ast.CommentGroup) string {
	if g == nil {
		return ""
	}
	return strings.Join(strings.Fields(g.Text()), " ")
}

func (d *pkgDocs) typeDoc(t reflect.Type) string { return d.types[t.Name()] }

func (d *pkgDocs) fieldDoc(t reflect.Type, goName string) string {
	return d.fields[t.Name()+"."+goName]
}
