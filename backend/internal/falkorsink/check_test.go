package falkorsink

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func stepOf(r CheckReport, name string) CheckStep {
	for _, s := range r.Steps {
		if s.Name == name {
			return s
		}
	}
	return CheckStep{Name: name, Status: "missing"}
}

func checkReport(t *testing.T, f *Fake, pw string) CheckReport {
	t.Helper()
	return Check(context.Background(), Config{Addr: f.Addr(), Password: pw, Timeout: 5 * time.Second}, kernel.NewSeededBytes(1))
}

// The check of a server passes on the Fake in every style, says whether the version is in the table of the supported ones, leaves no graph
// behind, and its report holds no password.
//
// [REQ-465]
func TestTheCheckOfAServerPassesInEveryStyleAndLeavesNoGraph(t *testing.T) {
	for _, style := range []FakeStyle{FakeC4, FakeRust6, FakeSilent} {
		f := NewFake(t, "", "check-pw-1234")
		f.SetStyle(style)
		r := checkReport(t, f, "check-pw-1234")
		if r.Failed() {
			t.Fatalf("%s: %+v", style.Name, r.Steps)
		}
		if got := stepOf(r, "version"); got.Status != StepOK || !strings.Contains(got.Detail, "supported") {
			t.Errorf("%s: version %+v", style.Name, got)
		}
		for _, name := range []string{"connect", "ping", "graph list", "index create", "index list", "values", "merge twice", "read only query", "read only refuses a write", "write link", "link made", "link gone", "node gone", "delete graph", "delete missing graph", "graph list after"} {
			if s := stepOf(r, name); s.Status != StepOK {
				t.Errorf("%s: %+v", name, s)
			}
		}
		if len(f.Graphs()) != 0 {
			t.Errorf("%s: the graph of the check stays: %v", style.Name, f.Graphs())
		}
		var text strings.Builder
		for _, s := range r.Steps {
			text.WriteString(s.Name + s.Detail)
		}
		if strings.Contains(text.String()+strings.Join(f.Log(), "\n"), "check-pw-1234") {
			t.Errorf("%s: the password is in the report or the log", style.Name)
		}
	}
}

// A version that is not in the table is said so, and the check goes on; the second CREATE INDEX and the same id in one batch are told, not judged.
//
// [REQ-465]
func TestTheCheckSaysAVersionThatIsNotInTheTableAndTellsWhatItSaw(t *testing.T) {
	f := NewFake(t, "", "")
	f.SetStyle(FakeStyle{Name: "future", GraphMissing: "ERR x", IndexExists: "ERR y", Product: "valkey", ProductVersion: "10.0.0", GraphVersion: 70100})
	r := checkReport(t, f, "")
	if r.Failed() {
		t.Fatalf("%+v", r.Steps)
	}
	if got := stepOf(r, "version"); got.Status != StepInfo || !strings.Contains(got.Detail, "7.1.0") || !strings.Contains(got.Detail, "not in the table") {
		t.Errorf("version %+v", got)
	}
	if got := stepOf(r, "index twice"); got.Status != StepInfo || !strings.Contains(got.Detail, "refused") {
		t.Errorf("index twice %+v", got)
	}
	if got := stepOf(r, "same id in one batch"); got.Status != StepInfo || !strings.Contains(got.Detail, "1 node") {
		t.Errorf("same id %+v", got)
	}
}

// A user who may not run a command fails the step of that command with the words of the server and what to do; a server that is not there
// fails at the connection and the check stops.
//
// [REQ-465]
func TestTheCheckSaysWhichCommandTheUserMayNotRun(t *testing.T) {
	f := NewFake(t, "", "")
	f.SetFault(FaultOn("GRAPH.DELETE", "", FakeNoPerm("GRAPH.DELETE")))
	r := checkReport(t, f, "")
	if !r.Failed() {
		t.Fatal("the check passed")
	}
	if got := stepOf(r, "delete graph"); got.Status != StepFail || !strings.Contains(got.Detail, "NOPERM") || !strings.Contains(got.Detail, "ACL") {
		t.Errorf("delete graph %+v", got)
	}
	if got := stepOf(r, "write node"); got.Status != StepOK {
		t.Errorf("a user who may write passes the writes: %+v", got)
	}
	f.SetFault(FaultOn("GRAPH.QUERY", "", FakeNoPerm("GRAPH.QUERY")))
	if got := stepOf(checkReport(t, f, ""), "index create"); got.Status != StepFail || !strings.Contains(got.Detail, "NOPERM") {
		t.Errorf("index create %+v", got)
	}
	dead := Check(context.Background(), Config{Addr: "127.0.0.1:1", Timeout: time.Second}, kernel.NewSeededBytes(1))
	if len(dead.Steps) != 1 || dead.Steps[0].Status != StepFail || dead.Steps[0].Name != "connect" {
		t.Errorf("a server that is not there: %+v", dead.Steps)
	}
}

// A user who may not run GRAPH.RO_QUERY fails the step of the read, and the report says what to do about it.
//
// [REQ-465][REQ-1181]
func TestTheCheckFailsTheReadStepForAUserWhoMayNotRunROQuery(t *testing.T) {
	f := NewFake(t, "", "")
	f.SetFault(FaultOn("GRAPH.RO_QUERY", "", FakeNoPerm("graph.ro_query")))
	r := checkReport(t, f, "")
	got := stepOf(r, "read only query")
	if !r.Failed() || got.Status != StepFail || !strings.Contains(got.Detail, "NOPERM") || !strings.Contains(got.Detail, "ACL") {
		t.Errorf("the read step is %+v", got)
	}
	if stepOf(r, "graph list after").Status != StepOK {
		t.Errorf("the check goes on to the end: %+v", r.Steps)
	}
}
