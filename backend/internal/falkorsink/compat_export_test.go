package falkorsink_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

func countLog(r *rig, prefix, contains string) int {
	n := 0
	for _, c := range r.fake.Log() {
		if strings.HasPrefix(c, prefix) && strings.Contains(c, contains) {
			n++
		}
	}
	return n
}

// The copy does the same in every wording of the server: the first load of a graph that is not there, a load again, a catch-up with the index
// already there. It never asks to delete a graph that is not there, never makes an index the list of the indexes shows, and the Fake sees no
// batch with the same id twice. The silent style (an error says only ERR) is the proof that no word is read.
//
// [REQ-460] [REQ-463] [REQ-464]
func TestTheCopyIsTheSameInEveryWordingOfTheServer(t *testing.T) {
	for _, style := range []falkorsink.FakeStyle{falkorsink.FakeC4, falkorsink.FakeRust6, falkorsink.FakeSilent} {
		t.Run(style.Name, func(t *testing.T) {
			r := newRig(t)
			r.fake.SetStyle(style)
			r.apply(r.fx.World(1, 2, 2))
			if out := r.must(false); !out.OK || !out.Full || out.Nodes != 7 || out.Relations != 6 {
				t.Fatalf("the first load: %+v", out)
			}
			if n := countLog(r, "GRAPH.DELETE", ""); n != 0 {
				t.Fatalf("a graph that was not there was asked to be deleted %d times", n)
			}
			indexes, want := countLog(r, "GRAPH.QUERY", "CREATE INDEX"), 0
			for _, props := range r.fake.Indexes("praxium_main") {
				want += len(props)
			}
			if indexes != want || want < 6 {
				t.Fatalf("each index is made once: %d made, %d there", indexes, want)
			}
			r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}})
			if out := r.must(false); !out.OK || out.Full || out.Nodes != 1 {
				t.Fatalf("the catch-up: %+v", out)
			}
			if n := countLog(r, "GRAPH.QUERY", "CREATE INDEX"); n != indexes {
				t.Fatalf("the index that is there was made again (%d, was %d)", n, indexes)
			}
			if out := r.must(true); !out.OK || !out.Full || len(r.fake.Nodes("praxium_main")) != 7 {
				t.Fatalf("the load again: %+v", out)
			}
			if n := countLog(r, "GRAPH.DELETE", "praxium_main"); n != 1 {
				t.Fatalf("a graph that is there is deleted once, got %d", n)
			}
			if n := r.fake.DuplicateBatches(); n != 0 {
				t.Fatalf("%d batches had the same id twice", n)
			}
		})
	}
}

// An index that somebody else made first (the graph is not empty, the index is there) is not made again, and the copy does not fail.
//
// [REQ-460]
func TestAnIndexThatIsThereBeforeTheCopyIsNotMadeAgain(t *testing.T) {
	for _, style := range []falkorsink.FakeStyle{falkorsink.FakeC4, falkorsink.FakeRust6, falkorsink.FakeSilent} {
		r := newRig(t)
		r.fake.SetStyle(style)
		c, err := falkorsink.Dial(context.Background(), falkorsink.Config{Addr: r.fake.Addr(), Password: "pw-for-the-test", Timeout: 5 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Query(context.Background(), "praxium_main", "CREATE INDEX FOR (n:`PhysicalServer`) ON (n.praxium_id)", nil); err != nil {
			t.Fatal(err)
		}
		_ = c.Close()
		r.apply(r.fx.World(1, 1, 2))
		if out, err := r.sync(true); err != nil || !out.OK {
			t.Fatalf("%s: %+v %v", style.Name, out, err)
		}
	}
}

// A server that fails in its own ways (a timeout, no permission, loading, busy, a queue that is full) is a failed copy with the code
// falkordb_query_failed and the words of the server in it; the cursor stays where it was, and the next copy catches up.
//
// [REQ-464]
func TestAServerThatFailsInItsOwnWaysFailsTheCopyAndTheNextOneCatchesUp(t *testing.T) {
	for name, text := range map[string]string{"timeout": falkorsink.FakeTimedOut, "noperm": falkorsink.FakeNoPerm("GRAPH.QUERY"), "loading": falkorsink.FakeLoading,
		"busy": falkorsink.FakeBusy, "retry": falkorsink.FakeRetry} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.apply(r.fx.World(1, 1, 2))
			r.must(false)
			seq := r.must(false).Seq
			r.apply(graph.Batch{Kind: graph.BatchSync, SourceID: "fixture", Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M7")}})
			r.fake.SetFault(falkorsink.FaultOn("GRAPH.QUERY", "MERGE", text))
			out, err := r.sync(false)
			if err == nil || out.OK || out.Code != string(falkorsink.CodeQuery) || out.Seq != seq || !strings.Contains(err.Error(), strings.Fields(text)[0]) {
				t.Fatalf("%+v %v", out, err)
			}
			r.fake.SetFault(nil)
			if out := r.must(false); !out.OK || out.Full || out.Nodes != 1 {
				t.Fatalf("the next copy: %+v", out)
			}
		})
	}
}

// A user who may not list the graphs cannot load one whole: the delete step reads the list. It is an error of the server, not a silent pass.
//
// [REQ-464]
func TestAUserWhoMayNotListTheGraphsFailsTheWholeLoadWithTheWordsOfTheServer(t *testing.T) {
	r := newRig(t)
	r.apply(r.fx.World(1, 1, 1))
	r.fake.SetFault(falkorsink.FaultOn("GRAPH.LIST", "", falkorsink.FakeNoPerm("GRAPH.LIST")))
	out, err := r.sync(false)
	if err == nil || out.OK || out.Code != string(falkorsink.CodeQuery) || !strings.Contains(err.Error(), "graph.list") {
		t.Fatalf("%+v %v", out, err)
	}
}
