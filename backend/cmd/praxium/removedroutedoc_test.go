package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The documents describe the routes there are. A route that ADR-0253 took away is named only where its history is told (the decision records and the release
// notes); the guides, the design documents and the requirements say the route that does the job now. The words a client of an earlier release would still send are
// answered with a fix by the server (movedRoutes), so a document has no need of them.
var removedRouteWords = []struct {
	what string
	rx   *regexp.Regexp
}{
	{"a question route that was taken away", regexp.MustCompile(`queries:(find|get|neighbors|health)\b`)},
	{"the list of objects by GET", regexp.MustCompile(`/v1/kgs/(?:\{kg\}|main|[A-Za-z0-9_-]+)/objects(?:[^A-Za-z0-9_/:{-]|$)`)},
	{"a saved query run with no KG in the path", regexp.MustCompile(`/v1/saved-queries/[^\s/` + "`" + `|]*:(?:run|explain)`)},
	{"a run or a trial named by its number", regexp.MustCompile(`(?:trial-ingests|sync-runs)/[0-9]+`)},
}

// [REQ-1863]
func TestTheDocumentsNameNoRouteThatWasTakenAway(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	var checked int
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "generated", "dist":
				return filepath.SkipDir
			}
			if slash == "docs/design-docs/adr" || slash == "docs/releases" {
				return filepath.SkipDir // the history of the decisions and of the releases
			}
			return nil
		}
		if !strings.HasSuffix(path, ".md") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		for i, line := range strings.Split(string(raw), "\n") {
			for _, w := range removedRouteWords {
				if m := w.rx.FindString(line); m != "" {
					t.Errorf("%s:%d names %s: %q", slash, i+1, w.what, m)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 50 {
		t.Fatalf("only %d documents were read: the walk does not reach the repository root", checked)
	}
}
