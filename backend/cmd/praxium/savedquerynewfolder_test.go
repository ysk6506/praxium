package main

import (
	"bytes"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// [REQ-592] [REQ-1861] [ADR-0208] [ADR-0253]
// A saved query saved over REST is a proposal on a server that has a data folder, also on a new install whose folder is empty: the first query is not stored
// by itself, it waits in review for the approval of another person (202), and nothing is in the table before the merge. Only a server started with
// -solo-approval, and a caller who holds the approver role, merges it in the call.
func TestSavedQueryOnAServerWithAnEmptyDataFolderGoesByProposal(t *testing.T) {
	dsn := pgconn.NewMigratedTestDatabase(t)
	d, _, stop := apiDeps(nil, nil)
	t.Cleanup(stop)
	d.open = systemOpen
	d.env.ReadFile = os.ReadFile
	var out, errOut bytes.Buffer
	if code := execute(ingestArgs("-store-dsn-file", dsnFile(t, dsn)), &out, &errOut, d); code != exitOK {
		t.Fatalf("the KG could not be made: %d %s\n%s", code, errOut.String(), out.String())
	}
	def := `{"id":"racks-by-name","title":"Racks by name","description":"The racks.","sql":"SELECT 1 AS n"}`
	for _, c := range []struct {
		name  string
		extra []string
		want  int
		state string
	}{
		{"by default", nil, http.StatusAccepted, "in_review"},
		{"with solo approval", []string{"-solo-approval"}, http.StatusCreated, "merged"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir() // an empty data folder: no definitions file yet
			if entries, _ := os.ReadDir(dir); len(entries) != 0 {
				t.Fatalf("the folder is not empty: %v", entries)
			}
			args := append([]string{"-store-data-dir", dir, "-dev-roles", "admin,operator,editor,approver", "-queries", "-queries-harden"}, c.extra...)
			s := gsdServe(t, dsn, args...)
			var seen []string
			code, body := s.gsdCall(t, &seen, "POST", "/v1/saved-queries", def, "key-new-folder-"+strings.ReplaceAll(c.name, " ", "-"))
			if code != c.want || gsdData(body)["state"] != c.state {
				t.Fatalf("the first saved query of a new install %s: %d %v", c.name, code, body)
			}
			// a query that waits in review is in no list yet; a merged one is
			code, list := s.gsdCall(t, &seen, "GET", "/v1/saved-queries", "", "")
			data, _ := list["data"].([]any)
			if code != http.StatusOK || (c.want == http.StatusAccepted) != (len(data) == 0) {
				t.Fatalf("the saved queries after the first save %s: %d %v", c.name, code, list)
			}
		})
	}
}
