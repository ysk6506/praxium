package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A data folder that a server serves is not written behind it (ADR-0252). Every helper starts with svg. The names are made up (example.test).

func discardLog() *slog.Logger { return slog.New(slog.DiscardHandler) }

// svgServer starts a server that serves the folder (-store file) and gives the wiring of a command that runs beside it: it has another process number, as a command of
// another process has.
func svgServer(t *testing.T, dir string) (server *lockServerFile, command wiring) {
	t.Helper()
	d, listeners, cancel := apiDeps(map[string]string{"/dev-token": fakeToken}, nil)
	d.open = systemOpen
	errFile, errText := logFile(t)
	done := make(chan int, 1)
	go func() {
		done <- execute([]string{"api", "serve", "-addr", "127.0.0.1:0", "-mode", "development", "-dev-token-file", "/dev-token", "-dev-roles", "viewer",
			"-store", "file", "-store-data-dir", dir}, &bytes.Buffer{}, errFile, d)
	}()
	select {
	case ln := <-listeners:
		server = &lockServerFile{addr: ln.Addr().String()}
	case code := <-done:
		t.Fatalf("the server exited with %d: %s", code, errText())
	case <-time.After(30 * time.Second):
		t.Fatalf("the server did not listen: %s", errText())
	}
	stopped := false
	server.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(server.stop)
	for i := 0; ; i++ { // the record names the address a moment after the server listens
		if strings.Contains(svgEntries(dir), server.addr) {
			break
		}
		if i > 200 {
			t.Fatal("the record of the server does not name its address")
		}
		time.Sleep(50 * time.Millisecond)
	}
	command = modelWiring(t)
	command.pid = func() int { return os.Getpid() + 1 }
	return server, command
}

// svgEntries is what the servers of the folder have written in their entries.
func svgEntries(dir string) string {
	var all strings.Builder
	for _, path := range entryPaths(dir) {
		raw, _ := os.ReadFile(path)
		all.Write(raw)
	}
	return all.String()
}

type lockServerFile struct {
	addr string
	stop func()
}

func svgFiles(t *testing.T) (source, mapping, model string) {
	t.Helper()
	source, mapping = impFiles(t, impSource("src_svg", "servers"), impMapping("", impFeed("f1", "servers")))
	return source, mapping, writeModelFile(t, orgModel)
}

// [REQ-1848]
// While a server serves the folder, "model apply", "ingest import" and "definitions revert" with -data-dir refuse, say who holds the folder and name the server as the way, and write
// nothing; when the server has ended the same commands write, and say that they wrote the folder directly.
func TestSvgAServedFolderIsNotWrittenBehindTheServer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	srv, cmd := svgServer(t, dir)
	source, mapping, org := svgFiles(t)
	for _, c := range []struct {
		name string
		run  func() (int, string, string)
	}{
		{"model apply", func() (int, string, string) { return modelCmd(t, cmd, "apply", "-file", org, "-data-dir", dir) }},
		{"ingest import", func() (int, string, string) {
			return impRun(t, cmd, "-data-dir", dir, "-source", source, "-mapping", mapping)
		}},
		{"definitions revert", func() (int, string, string) { return defCmd(t, cmd, "revert", "-to", "D-1", "-data-dir", dir) }},
	} {
		code, out, errOut := c.run()
		for _, want := range []string{"is served by another praxium server", "address " + srv.addr, "risk grade and the approval"} {
			if code != exitFailure || !strings.Contains(errOut, want) {
				t.Errorf("%s while a server serves the folder: %d, wants %q\n%s%s", c.name, code, want, out, errOut)
			}
		}
		if c.name != "definitions revert" && !strings.Contains(errOut, "-endpoint") {
			t.Errorf("%s does not name the server as the way: %s", c.name, errOut)
		}
		if definitionsExist(dir) {
			t.Fatalf("%s wrote the folder behind the server", c.name)
		}
	}
	srv.stop()
	if raw, err := os.ReadFile(filepath.Join(dir, servingFile)); err != nil || len(raw) != 0 {
		t.Errorf("a server that ended leaves no record: %v %q", err, raw)
	}
	code, out, errOut := modelCmd(t, cmd, "apply", "-file", org, "-data-dir", dir)
	if code != exitOK || !strings.Contains(out, "stored D-1") || !strings.Contains(out, "wrote the data folder directly") || strings.Contains(out, "not running any more") {
		t.Fatalf("the folder of a server that ended: %d\n%s%s", code, out, errOut)
	}
}

// [REQ-1848]
// A folder with no server is written, the command says that it wrote it directly and the definitions auditor has the change; the file of the mark is empty afterwards.
func TestSvgAFolderWithNoServerIsWrittenAndAudited(t *testing.T) {
	d := modelWiring(t)
	tape := &auditTape{}
	d.audit = tape
	dir := filepath.Join(t.TempDir(), "data")
	source, mapping, org := svgFiles(t)
	code, out, errOut := modelCmd(t, d, "apply", "-file", org, "-data-dir", dir)
	if code != exitOK || !strings.Contains(out, "wrote the data folder directly") || len(tape.changes) != 1 || tape.changes[0].SetNo != 1 {
		t.Fatalf("model apply: %d %+v\n%s%s", code, tape.changes, out, errOut)
	}
	if code, out, errOut = impRun(t, d, "-data-dir", dir, "-source", source, "-mapping", mapping); code != exitOK || !strings.Contains(out, "wrote the data folder directly") || len(tape.changes) != 2 {
		t.Fatalf("ingest import: %d %+v\n%s%s", code, tape.changes, out, errOut)
	}
	if code, out, errOut = defCmd(t, d, "revert", "-to", "D-1", "-data-dir", dir); code != exitOK || !strings.Contains(out, "wrote the data folder directly") || len(tape.changes) != 3 {
		t.Fatalf("definitions revert: %d %+v\n%s%s", code, tape.changes, out, errOut)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, servingFile)); err != nil || len(raw) != 0 {
		t.Errorf("a command that ended leaves no record: %v %q", err, raw)
	}
	if code, out, _ = modelCmd(t, d, "apply", "-file", org, "-data-dir", dir, "--json"); code != exitOK || strings.Contains(out, "note:") {
		t.Errorf("a JSON answer carries no note: %d %s", code, out)
	}
}

// [REQ-1848]
// The record that a server left without letting go of the folder (the system dropped its lock) is no one's claim: the command writes, and says that the record is stale.
func TestSvgARecordOfAServerThatEndedIsNotAPermanentBlock(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	left := `{"kind":"server","pid":4242,"addr":"192.0.2.10:8080","since":"2030-01-02T03:04:05Z"}`
	if err := os.WriteFile(filepath.Join(dir, servingFile), []byte(left), 0o640); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, orgModel), "-data-dir", dir)
	if !lockDropsAtExit {
		if code != exitFailure || !strings.Contains(errOut, "is served by another praxium server") {
			t.Fatalf("on a system whose lock does not go with the process the record stays a claim: %d\n%s%s", code, out, errOut)
		}
		return
	}
	for _, want := range []string{"process 4242", "192.0.2.10:8080", "not running any more", "stored D-1"} {
		if code != exitOK || !strings.Contains(out, want) {
			t.Fatalf("a stale record: %d, wants %q\n%s%s", code, want, out, errOut)
		}
	}
}

// [REQ-1848]
// A server that dies without letting go (its record stays in the file, and the system drops the lock as the process ends) blocks a command while it lives and no longer once it
// is gone. The death is the close of the file the lock is held on, which is what the system does to a process that ends however it ends.
func TestSvgAServerThatDiesBlocksNoOneAfterwards(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	held, _, err := takeMark(dir, servingRecord{Kind: holderServer, PID: 4242, Addr: "192.0.2.10:8080", Since: "2030-01-02T03:04:05Z"}, true)
	if err != nil {
		t.Fatal(err)
	}
	d := modelWiring(t)
	org := writeModelFile(t, orgModel)
	code, out, errOut := modelCmd(t, d, "apply", "-file", org, "-data-dir", dir)
	if code != exitFailure || !strings.Contains(errOut, "process 4242") || definitionsExist(dir) {
		t.Fatalf("a server of another process holds the folder: %d\n%s%s", code, out, errOut)
	}
	_ = held.entry.Close() // the process ends: the system drops the locks, the record stays
	_ = held.file.Close()
	if raw := svgEntries(dir); !strings.Contains(raw, "4242") {
		t.Fatalf("the record stays in the entry: %q", raw)
	}
	code, out, errOut = modelCmd(t, d, "apply", "-file", org, "-data-dir", dir)
	if lockDropsAtExit && (code != exitOK || !strings.Contains(out, "process 4242") || !strings.Contains(out, "not running any more")) {
		t.Fatalf("after the server died: %d\n%s%s", code, out, errOut)
	}
}

// [REQ-1848]
// Servers of two databases may serve one folder: both hold the mark, a command is refused while either of them lives and goes on once both ended, and a server that starts
// while a command writes the folder says so and does not start.
func TestSvgTwoServersMayServeOneFolderAndACommandNeedsBothGone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	d := modelWiring(t)
	o := serveOptions{store: storeFile, storeDataDir: dir}
	first, err := holdFolderForServer(o, d, discardLog())
	if err != nil || first == nil {
		t.Fatalf("the first server: %v", err)
	}
	first.listening("192.0.2.10:8080")
	second, err := holdFolderForServer(o, d, discardLog())
	if err != nil || second == nil {
		t.Fatalf("the second server: %v", err)
	}
	cmd := d
	cmd.pid = func() int { return os.Getpid() + 1 }
	org := writeModelFile(t, orgModel)
	if code, out, errOut := modelCmd(t, cmd, "apply", "-file", org, "-data-dir", dir); code != exitFailure || definitionsExist(dir) {
		t.Fatalf("a command while both servers serve the folder: %d\n%s%s", code, out, errOut)
	}
	first.release()
	if code, out, errOut := modelCmd(t, cmd, "apply", "-file", org, "-data-dir", dir); code != exitFailure || definitionsExist(dir) {
		t.Fatalf("a command while the second server serves the folder: %d\n%s%s", code, out, errOut)
	}
	second.release()
	if code, out, errOut := modelCmd(t, cmd, "apply", "-file", org, "-data-dir", dir); code != exitOK || strings.Contains(out, "not running any more") {
		t.Fatalf("a command once both servers ended: %d\n%s%s", code, out, errOut)
	}
	// a command that holds the folder keeps a server from starting, for the few seconds it takes
	held, _, err := takeMark(dir, servingRecord{Kind: holderCommand, PID: 4242, Command: "model apply"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer held.release()
	was := markWaitRounds
	markWaitRounds = 0
	defer func() { markWaitRounds = was }()
	if _, err := holdFolderForServer(o, d, discardLog()); err == nil || !strings.Contains(err.Error(), "being written by praxium model apply") {
		t.Fatalf("a server while a command writes the folder: %v", err)
	}
	if m, err := holdFolderForServer(serveOptions{store: storeMemory}, d, discardLog()); m != nil || err != nil {
		t.Errorf("a store with no folder has nothing to mark: %v %v", m, err)
	}
}
