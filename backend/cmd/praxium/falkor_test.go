package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The tests of the copy of the KGs into FalkorDB (ADR-0172). Every helper starts with fko, so that none meets a name of another test file of
// this folder.

const fkoPassword = "fko-password-for-the-test"

// fkoArgs is the ingest run of the sample with the flags that copy the KG into the fake FalkorDB.
func fkoArgs(r *irpRig, t *testing.T, f *falkorsink.Fake, extra ...string) []string {
	t.Helper()
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword+"\n"))
	return r.irpArgs(append([]string{"-falkordb-addr", f.Addr(), "-falkordb-password-file", pw}, extra...)...)
}

func fkoNoPassword(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(s, fkoPassword) {
			t.Fatalf("the password is in %q", s)
		}
	}
}

// A run copies the KG into the graph praxium_main of FalkorDB and says so in a line of its report; the second run of the same files
// writes nothing; the objects are nodes by the label of their type and the links are relationships.
//
// [REQ-460] [REQ-463] [REQ-466]
func TestFkoARunCopiesTheKGIntoFalkorDBAndASecondRunWritesNothing(t *testing.T) {
	r := irpNew(t)
	f := falkorsink.NewFake(t, "", fkoPassword)
	code, out, errOut := r.irpExec(fkoArgs(r, t, f, "-times", "2")...)
	if code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	runs := strings.Split(out, "ingest run=")
	irpHas(t, "the first run", runs[1], "falkordb: ok graph=praxium_main whole nodes=10 relationships=8 removed=0")
	irpHas(t, "the second run", runs[2], "falkordb: ok graph=praxium_main changes nodes=0 relationships=0 removed=0")
	nodes, rels := f.Nodes("praxium_main"), f.Rels("praxium_main")
	if len(nodes) != 10 || len(rels) != 8 {
		t.Fatalf("%d nodes and %d relationships", len(nodes), len(rels))
	}
	labels := map[string]int{}
	for id, n := range nodes {
		labels[n.Label]++
		if n.Props["praxium_id"] != id {
			t.Fatalf("a node has no praxium_id: %+v", n)
		}
	}
	if labels["PhysicalServer"] != 3 {
		t.Fatalf("labels %v", labels)
	}
	fkoNoPassword(t, out, errOut, strings.Join(f.Log(), "\n"))
}

// With -json the report has the copy as an object.
//
// [REQ-466]
func TestFkoWithJSONTheReportHasTheCopy(t *testing.T) {
	r := irpNew(t)
	f := falkorsink.NewFake(t, "", fkoPassword)
	code, out, errOut := r.irpExec(fkoArgs(r, t, f, "-json", "-falkordb-graph", "g_{kg}")...)
	if code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	var got struct {
		FalkorDB struct {
			OK            bool   `json:"ok"`
			Graph         string `json:"graph"`
			Whole         bool   `json:"whole"`
			Nodes         int64  `json:"nodes"`
			Relationships int64  `json:"relationships"`
		} `json:"falkordb"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if !got.FalkorDB.OK || got.FalkorDB.Graph != "g_main" || !got.FalkorDB.Whole || got.FalkorDB.Nodes != 10 || got.FalkorDB.Relationships != 8 {
		t.Fatalf("%+v", got.FalkorDB)
	}
	if len(f.Nodes("g_main")) != 10 || len(f.Nodes("praxium_main")) != 0 {
		t.Fatal("the graph name of the flag was not used")
	}
}

// FalkorDB that fails, or is not there, or does not take the password, does not fail the run: the KG is applied, the report says why in a
// code, the exit is 0, and the next run catches the graph up. The password is in no output.
//
// [REQ-464] [REQ-461]
func TestFkoAFailureOfFalkorDBDoesNotFailTheRunAndTheNextRunCatchesUp(t *testing.T) {
	r := irpNew(t)
	f := falkorsink.NewFake(t, "", fkoPassword)
	f.SetFault(func(args []string) string {
		if args[0] == "GRAPH.QUERY" && strings.Contains(args[2], "MERGE") {
			return "ERR Out of memory"
		}
		return ""
	})
	code, out, errOut := r.irpExec(fkoArgs(r, t, f)...)
	if code != exitOK || !strings.Contains(out, "end=succeeded") || !strings.Contains(out, "falkordb: failed graph=praxium_main code=falkordb_query_failed") {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	f.SetFault(nil)
	code, out, errOut = r.irpExec(fkoArgs(r, t, f)...)
	if code != exitOK || !strings.Contains(out, "falkordb: ok graph=praxium_main whole nodes=10 relationships=8") || len(f.Nodes("praxium_main")) != 10 {
		t.Fatalf("the next run must load the graph whole: code %d: %s\n%s", code, errOut, out)
	}
	for name, args := range map[string][]string{
		"not there":      r.irpArgs("-falkordb-addr", "127.0.0.1:1"),
		"wrong password": r.irpArgs("-falkordb-addr", f.Addr(), "-falkordb-password-file", putFile(t, t.TempDir(), "bad.pw", []byte("wrong-"+fkoPassword))),
	} {
		code, out, errOut = r.irpExec(args...)
		want := map[string]string{"not there": "falkordb_unreachable", "wrong password": "falkordb_auth_failed"}[name]
		if code != exitOK || !strings.Contains(out, "end=succeeded") || !strings.Contains(out, "code="+want) {
			t.Fatalf("%s: code %d: %s\n%s", name, code, errOut, out)
		}
		fkoNoPassword(t, out, errOut)
	}
}

// An object that is not in the files any more is deleted from the graph with its relationships, and only that is written.
//
// [REQ-463]
func TestFkoARetiredObjectIsDeletedFromTheGraph(t *testing.T) {
	r := irpNew(t)
	f := falkorsink.NewFake(t, "", fkoPassword)
	if code, out, errOut := r.irpExec(fkoArgs(r, t, f)...); code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	before := len(f.Nodes("praxium_main"))
	dir := t.TempDir()
	servers, err := os.ReadFile(sampleDir + "sample/servers.csv")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(servers), "\n"), "\n")
	fewer := putFile(t, dir, "servers.csv", []byte(strings.Join(lines[:len(lines)-1], "\n")+"\n"))
	args := fkoArgs(r, t, f, "-accept", "mass_loss,incomplete")
	for i, a := range args {
		if a == "ds_servers="+sampleDir+"sample/servers.csv" {
			args[i] = "ds_servers=" + fewer
		}
	}
	// a record that no run shows is closed once it was unseen for three runs and a day (ingest.UnseenRuns, ingest.UnseenSpan)
	var out, errOut string
	var code int
	for i := 0; i < 3; i++ {
		r.irpAdvance(13 * time.Hour)
		code, out, errOut = r.irpExec(args...)
		if code != exitOK || !strings.Contains(out, "falkordb: ok graph=praxium_main changes") {
			t.Fatalf("run %d: code %d: %s\n%s", i+1, code, errOut, out)
		}
	}
	after := len(f.Nodes("praxium_main"))
	if after >= before {
		t.Fatalf("the nodes were %d and are %d: a retired object stays in the graph\n%s", before, after, out)
	}
	for id, rel := range f.Rels("praxium_main") {
		if _, ok := f.Nodes("praxium_main")[rel.Src]; !ok {
			t.Fatalf("the relationship %s has no source node", id)
		}
		if _, ok := f.Nodes("praxium_main")[rel.Dst]; !ok {
			t.Fatalf("the relationship %s has no target node", id)
		}
	}
}

// kg export falkordb writes a KG whole, and says why when it cannot.
//
// [REQ-465]
func TestFkoKGExportWritesTheKGWhole(t *testing.T) {
	r := irpNew(t)
	if code, out, errOut := r.irpExec(r.irpArgs()...); code != exitOK {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	f := falkorsink.NewFake(t, "", fkoPassword)
	pw := putFile(t, t.TempDir(), "falkordb.pw", []byte(fkoPassword))
	code, out, errOut := r.irpExec("kg", "export", "falkordb", "-store-dsn-file", r.dsn, "-falkordb-addr", f.Addr(), "-falkordb-password-file", pw)
	if code != exitOK || !strings.Contains(out, "falkordb: ok graph=praxium_main whole nodes=10 relationships=8") || len(f.Nodes("praxium_main")) != 10 {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	code, out, errOut = r.irpExec("kg", "export", "falkordb", "-store-dsn-file", r.dsn, "-falkordb-addr", f.Addr(), "-falkordb-password-file", pw)
	if code != exitOK || !strings.Contains(out, "whole") {
		t.Fatalf("a second export is whole again: code %d: %s\n%s", code, errOut, out)
	}
	for _, args := range [][]string{{"kg", "export", "falkordb", "-store-dsn-file", r.dsn}, {"kg", "export", "falkordb", "-falkordb-addr", f.Addr()}, {"kg", "export", "nowhere"},
		{"kg", "export", "falkordb", "-store-dsn-file", r.dsn, "-falkordb-addr", f.Addr(), "-falkordb-graph", "no_placeholder"},
		{"kg", "export", "falkordb", "-store-dsn-file", r.dsn, "-falkordb-addr", f.Addr(), "-kg", "nothing"}} {
		code, _, errOut = r.irpExec(args...)
		if code == exitOK {
			t.Errorf("%v must fail", args)
		}
		fkoNoPassword(t, errOut)
	}
}

// [REQ-460] The copy keeps the outcomes of the newest runs only, so that a server that nobody asks does not keep one for every run it made.
func TestFkoTheCopyKeepsTheOutcomesOfTheNewestRunsOnly(t *testing.T) {
	c := &falkorCopy{last: map[int64]graph.ExportState{}}
	for no := int64(1); no <= 3*maxOutcomes; no++ {
		c.remember(no, graph.ExportState{Seq: no})
	}
	if len(c.last) != maxOutcomes {
		t.Fatalf("%d outcomes kept, want %d", len(c.last), maxOutcomes)
	}
	if c.outcomeOf(1) != nil || c.outcomeOf(2*maxOutcomes) != nil {
		t.Errorf("an old run still has its outcome")
	}
	if o := c.outcomeOf(3 * maxOutcomes); o == nil || o.Seq != 3*maxOutcomes {
		t.Errorf("the newest run lost its outcome: %v", o)
	}
}
