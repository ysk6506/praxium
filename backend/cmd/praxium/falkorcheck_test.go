package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
)

func fckRun(t *testing.T, files map[string]string, args ...string) (int, string, string) {
	t.Helper()
	d, _, stop := apiDeps(files, nil)
	t.Cleanup(stop)
	var out, errOut bytes.Buffer
	code := execute(args, &out, &errOut, d)
	return code, out.String(), errOut.String()
}

// praxium falkordb check tries a server with a password that is only a file: the report says each step, the exit code is 0 when none failed,
// and the password is in no line.
//
// [REQ-465]
func TestFckTheCheckCommandReportsEachStepAndNeverTheLoginPassword(t *testing.T) {
	f := falkorsink.NewFake(t, "", fkoPassword)
	code, out, errOut := fckRun(t, map[string]string{"pw": fkoPassword + "\n"}, "falkordb", "check", "-falkordb-addr", f.Addr(), "-falkordb-password-file", "pw")
	if code != exitOK || errOut != "" {
		t.Fatalf("code %d: %s\n%s", code, errOut, out)
	}
	for _, want := range []string{"praxium falkordb check: " + f.Addr(), "ok    connect", "ok    values", "ok    delete missing graph", "result: ", " 0 FAIL"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	fkoNoPassword(t, out, errOut, strings.Join(f.Log(), "\n"))
	if len(f.Graphs()) != 0 {
		t.Fatalf("the graph of the check stays: %v", f.Graphs())
	}
}

// A step that fails makes the exit code 1 and says why; a wrong password is a failed connection, with no password in the line; a missing flag
// and a word that is not a command are usage errors.
//
// [REQ-465]
func TestFckTheCheckCommandFailsWithANonZeroCodeAndUsageErrorsAreUsage(t *testing.T) {
	f := falkorsink.NewFake(t, "", "")
	f.SetFault(falkorsink.FaultOn("GRAPH.DELETE", "", falkorsink.FakeNoPerm("GRAPH.DELETE")))
	code, out, _ := fckRun(t, nil, "falkordb", "check", "-falkordb-addr", f.Addr())
	if code != exitFailure || !strings.Contains(out, "FAIL  delete graph") || !strings.Contains(out, "NOPERM") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	g := falkorsink.NewFake(t, "", "the-right-password-for-the-test")
	code, out, _ = fckRun(t, map[string]string{"pw": "the-wrong-password-for-the-test"}, "falkordb", "check", "-falkordb-addr", g.Addr(), "-falkordb-password-file", "pw")
	if code != exitFailure || !strings.Contains(out, "FAIL  connect") {
		t.Fatalf("code %d:\n%s", code, out)
	}
	if strings.Contains(out, "the-wrong-password-for-the-test") || strings.Contains(out, "the-right-password-for-the-test") {
		t.Fatalf("a password is in the report:\n%s", out)
	}
	for _, args := range [][]string{{"falkordb"}, {"falkordb", "nothing"}, {"falkordb", "check"}, {"falkordb", "check", "extra", "-falkordb-addr", f.Addr()},
		{"falkordb", "check", "-falkordb-addr", f.Addr(), "-falkordb-ca-file", "ca.pem"}} {
		if code, _, _ := fckRun(t, nil, args...); code == exitOK {
			t.Errorf("%v: code %d", args, code)
		}
	}
	if code, out, _ := fckRun(t, nil, "falkordb", "check", "--help"); code != exitOK || !strings.Contains(out, "falkordb check") {
		t.Errorf("help: %d %s", code, out)
	}
}
