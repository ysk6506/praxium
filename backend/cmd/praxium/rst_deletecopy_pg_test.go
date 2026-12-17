package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
)

// The deletion of a KG that has a copy in a graph store (ADR-0254 decision 2): a copy that cannot be removed is not passed over in silence. The request says so, with the
// cause taken out of the shapes of a secret, the audit record says so, the KG stays, and the person who asked can try again or let the copy stay. Everything goes over REST;
// the graph store is a fake that answers every command with an error, as a store that cannot be reached does.

const rstStoreLeak = "token=example-leak-0001"

// rstDeleteSetup serves a KG that was read into and copied into the fake graph store, and asks for its deletion and approves it while the store fails.
func rstDeleteSetup(t *testing.T) (*irwServer, *falkorsink.Fake) {
	t.Helper()
	fd := falkorsink.NewFake(t, "", fkoPassword)
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	s, _ := rstServeTuned(t, "-solo-approval", nil, "-falkordb-addr", fd.Addr(), "-falkordb-password-file", pw)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	rstReadIn(t, s, "src_files", "src_files")
	for i := 0; !strings.Contains(strings.Join(fd.Graphs(), " "), "praxium_main"); i++ {
		if i == 300 {
			t.Fatalf("the KG was not copied into the graph store: %v %s", fd.Graphs(), s.errs())
		}
		time.Sleep(100 * time.Millisecond)
	}
	fd.SetFault(func([]string) string { return "ERR the store cannot be reached " + rstStoreLeak })
	one := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "")
	req := rstDo(t, s, http.MethodDelete, "/v1/kgs/main?confirm=main", "", "", "If-Match", one.header.Get("ETag"))
	rstOK(t, "ask for the deletion", req, http.StatusAccepted)
	rstOK(t, "approve", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-approve", `{}`), http.StatusAccepted)
	failed := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state")
	if irwAt(failed.doc, "data", "state") != "failed" || irwAt(failed.doc, "data", "error", "code") != "graph_store.copy_not_removed" ||
		irwAt(failed.doc, "data", "graph_store_copy", "state") != "not_removed" || irwAt(failed.doc, "data", "graph_store_copy", "name") != "praxium_main" {
		t.Fatalf("the deletion while the store fails: %s", failed.text)
	}
	msg, _ := irwAt(failed.doc, "data", "error", "message").(string)
	if !strings.Contains(msg, "not deleted") || !strings.Contains(msg, ":retry") || strings.Contains(failed.text, "example-leak-0001") {
		t.Errorf("the words of the failure: %s", failed.text)
	}
	return s, fd
}

// rstEnded is the line of the audit record about how the deletion ended, in the answer of the route of the record.
func rstEnded(t *testing.T, s *irwServer) []any {
	t.Helper()
	a := rstDo(t, s, http.MethodGet, "/v1/audit-records?filter[action][equals]=kg_deletion_ended&limit=20", "")
	rstOK(t, "the audit record", a, http.StatusOK)
	if strings.Contains(a.text, "example-leak-0001") {
		t.Errorf("a secret is in the audit record: %s", a.text)
	}
	rows, _ := irwAt(a.doc, "data").([]any)
	return rows
}

// [REQ-1891]
// A copy that cannot be removed stops the deletion with the KG still there, the request and the audit record say so without the secret in the cause, and a retry once the
// graph store answers again deletes the KG and the copy.
func TestRstDeletionStopsWhenTheCopyInTheGraphStoreCannotBeRemovedAndGoesOnWithARetry(t *testing.T) {
	s, fd := rstDeleteSetup(t)
	if kg := rstDo(t, s, http.MethodGet, "/v1/kgs/main", ""); kg.status != http.StatusOK {
		t.Errorf("the KG after the failed deletion: %d %s", kg.status, kg.text)
	}
	rows := rstEnded(t, s)
	if len(rows) != 1 || !strings.Contains(rows0(rows), `"graph_copy":"not_removed"`) || !strings.Contains(rows0(rows), "graph_store.copy_not_removed") || !strings.Contains(rows0(rows), `"outcome":"failed"`) {
		t.Errorf("the audit record of the failed deletion: %v", rows)
	}
	// the store still fails: the retry fails the same way, and the request says so again
	rstOK(t, "retry", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:retry", "rst-retry-1", `{}`), http.StatusAccepted)
	again := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state")
	if irwAt(again.doc, "data", "state") != "failed" || irwAt(again.doc, "data", "graph_store_copy", "state") != "not_removed" {
		t.Fatalf("the retry while the store fails: %s", again.text)
	}
	// the store answers again: the retry deletes the copy and the KG
	fd.SetFault(nil)
	rstOK(t, "retry", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:retry", "rst-retry-2", `{}`), http.StatusAccepted)
	done := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state")
	if irwAt(done.doc, "data", "state") != "deleted" || irwAt(done.doc, "data", "graph_store_copy", "state") != "removed" || irwAt(done.doc, "data", "error") != nil {
		t.Fatalf("the retry after the store answers: %s", done.text)
	}
	if got := strings.Join(fd.Graphs(), " "); strings.Contains(got, "praxium_main") {
		t.Errorf("the copy is still in the graph store: %s", got)
	}
	if kg := rstDo(t, s, http.MethodGet, "/v1/kgs/main", ""); kg.status != http.StatusNotFound {
		t.Errorf("the KG after the retry: %d %s", kg.status, kg.text)
	}
	if late := rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:retry", "rst-retry-3", `{}`); late.status != http.StatusConflict {
		t.Errorf("a retry of a deletion that is done: %d %s", late.status, late.text)
	}
	if rows := rstEnded(t, s); len(rows) != 3 || !strings.Contains(rows0(rows), `"graph_copy":"removed"`) {
		t.Errorf("the lines of the audit record after the retries: %v", rows)
	}
	s.irwNone(t)
}

// [REQ-1891]
// An operator who cannot wait for the graph store lets the copy stay: the KG is deleted, the request and the audit record say the copy is left and name it, so that it is
// removed in the graph store by hand.
func TestRstDeletionThatLeavesTheCopyNamesTheCopyThatStays(t *testing.T) {
	s, fd := rstDeleteSetup(t)
	rstOK(t, "retry and leave the copy", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:retry", "rst-retry-leave", `{"leave_graph_copy":true}`), http.StatusAccepted)
	done := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state")
	if irwAt(done.doc, "data", "state") != "deleted" || irwAt(done.doc, "data", "graph_store_copy", "state") != "left" || irwAt(done.doc, "data", "graph_store_copy", "name") != "praxium_main" {
		t.Fatalf("the deletion that leaves the copy: %s", done.text)
	}
	if got := strings.Join(fd.Graphs(), " "); !strings.Contains(got, "praxium_main") {
		t.Errorf("the copy that was to stay is gone: %s", got)
	}
	if kg := rstDo(t, s, http.MethodGet, "/v1/kgs/main", ""); kg.status != http.StatusNotFound {
		t.Errorf("the KG after the deletion: %d %s", kg.status, kg.text)
	}
	rows := rstEnded(t, s)
	if len(rows) != 2 || !strings.Contains(rows0(rows), `"graph_copy":"left"`) || !strings.Contains(rows0(rows), `"graph_name":"praxium_main"`) {
		t.Errorf("the audit record of the deletion that leaves the copy: %v", rows)
	}
	s.irwNone(t)
}

// rows0 is the newest line of the audit record as text.
func rows0(rows []any) string {
	if len(rows) == 0 {
		return ""
	}
	return jsonText(rows[0])
}

// [REQ-1891]
// While the copy of a KG in a graph store is being removed the KG is still there and a run is refused with the reason deleting; once the deletion has taken the KG away it
// reads as not found, and so does a start of a run into it.
func TestRstAKGWhoseDeletionHasStartedRefusesRunsAndThenReadsAsNotFound(t *testing.T) {
	fd := falkorsink.NewFake(t, "", fkoPassword)
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	s, _ := rstServeTuned(t, "-solo-approval", nil, "-falkordb-addr", fd.Addr(), "-falkordb-password-file", pw)
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-make", `{"name":"scratch","role":"test"}`), http.StatusCreated)
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	first := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-del-first", `{"kg":"scratch","source_id":"src_files","accept":["first_apply"]}`)
	rstOK(t, "the first run", first, http.StatusAccepted)
	if end := rstRunEnd(t, s, irwRunID(t, first)); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the first run: %s", end.text)
	}
	for i := 0; !strings.Contains(strings.Join(fd.Graphs(), " "), "praxium_scratch"); i++ {
		if i == 300 {
			t.Fatalf("the KG was not copied into the graph store: %v %s", fd.Graphs(), s.errs())
		}
		time.Sleep(100 * time.Millisecond)
	}
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fd.SetFault(func([]string) string {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return ""
	})
	one := rstDo(t, s, http.MethodGet, "/v1/kgs/scratch", "")
	rstOK(t, "ask for the deletion", rstDo(t, s, http.MethodDelete, "/v1/kgs/scratch?confirm=scratch", "", "", "If-Match", one.header.Get("ETag")), http.StatusAccepted)
	rstOK(t, "approve", rstDo(t, s, http.MethodPost, "/v1/kg-deletions/KD-000001:approve", "rst-approve", `{}`), http.StatusAccepted)
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatalf("the deletion did not reach the graph store: %s", s.errs())
	}
	busy := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-del-busy", `{"kg":"scratch","source_id":"src_files"}`)
	if busy.status != http.StatusConflict || irwAt(busy.doc, "params", "reason") != "deleting" {
		t.Errorf("a run while the copy is removed: %d %s", busy.status, busy.text)
	}
	close(release)
	if gone := rstPoll(t, s, "/v1/kg-deletions/KD-000001", []string{"deleted", "failed"}, "data", "state"); irwAt(gone.doc, "data", "state") != "deleted" {
		t.Fatalf("the deletion: %s", gone.text)
	}
	if kg := rstDo(t, s, http.MethodGet, "/v1/kgs/scratch", ""); kg.status != http.StatusNotFound {
		t.Errorf("the KG after its deletion: %d %s", kg.status, kg.text)
	}
	if late := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-del-late", `{"kg":"scratch","source_id":"src_files"}`); late.status != http.StatusNotFound {
		t.Errorf("a run into the KG after its deletion: %d %s", late.status, late.text)
	}
}
