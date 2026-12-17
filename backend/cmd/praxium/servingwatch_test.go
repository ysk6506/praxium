package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The entries of the servers and the look at the mark (ADR-0252). Every helper starts with svw. The addresses are made up (192.0.2.0/24).

// svwLog is a log that the watcher of a server writes to while the test reads it.
type svwLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *svwLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *svwLog) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func svwServer(t *testing.T, dir string, pid int, addr string, log *slog.Logger) *folderMark {
	t.Helper()
	d := modelWiring(t)
	d.pid = func() int { return pid }
	m, err := holdFolderForServer(serveOptions{store: storeFile, storeDataDir: dir}, d, log)
	if err != nil || m == nil {
		t.Fatalf("server %d: %v", pid, err)
	}
	m.listening(addr)
	t.Cleanup(m.release)
	return m
}

// svwRefused says what a command that wants the folder is told.
func svwRefused(t *testing.T, dir string) string {
	t.Helper()
	m, held, err := takeMark(dir, servingRecord{Kind: holderCommand, PID: os.Getpid() + 1, Command: "model apply"}, false)
	if err == nil {
		m.release()
		return ""
	}
	if kernel.CodeOf(err) != filejournal.CodeLocked {
		t.Fatalf("the refusal of a command: %v", err)
	}
	return heldBy(dir, held)
}

func svwWait(t *testing.T, what string, done func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if done() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("not within 10 seconds: %s", what)
}

// [REQ-1852]
// Two servers share a folder and one of them ends: the other's record stays, and a command is refused with the address of the server that is still alive; while both live it
// is told both addresses. Nothing the first one wrote is cleared by the second one's end.
func TestSvwServerThatEndsDoesNotClearTheRecordOfTheOther(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	first := svwServer(t, dir, 4001, "192.0.2.10:8080", discardLog())
	second := svwServer(t, dir, 4002, "192.0.2.11:8080", discardLog())
	both := svwRefused(t, dir)
	for _, want := range []string{"192.0.2.10:8080", "192.0.2.11:8080", "process 4001", "process 4002"} {
		if !strings.Contains(both, want) {
			t.Errorf("a command while two servers serve the folder, wants %q: %s", want, both)
		}
	}
	second.release() // the later server exits (SIGTERM)
	one := svwRefused(t, dir)
	if !strings.Contains(one, "address 192.0.2.10:8080") || !strings.Contains(one, "process 4001") || strings.Contains(one, "192.0.2.11") {
		t.Errorf("a command while the first server serves alone: %s", one)
	}
	first.release()
	if refused := svwRefused(t, dir); refused != "" {
		t.Errorf("a command once both ended is refused: %s", refused)
	}
	if left := entryPaths(dir); len(left) != 0 {
		t.Errorf("servers that ended leave no entry: %v", left)
	}
}

// [REQ-1852]
// A person removes the file SERVING (or puts another file in its place) while a server runs: within a short time the server makes it again, locks it again and warns, so a command
// still does not get the folder. The same for the entry of the server.
func TestSvwServerMakesItsFilesAgainWhenTheyAreRemovedOrReplaced(t *testing.T) {
	was := markWatchEvery
	markWatchEvery = 20 * time.Millisecond
	defer func() { markWatchEvery = was }()
	dir := filepath.Join(t.TempDir(), "data")
	log := &svwLog{}
	m := svwServer(t, dir, 4001, "192.0.2.10:8080", slog.New(slog.NewTextHandler(log, nil)))
	servingPath := filepath.Join(dir, servingFile)
	mine := func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return sameFileAt(m.file, servingPath) && sameFileAt(m.entry, m.entryPath)
	}
	held := func() bool { // a try for the exclusive lock of the file by its name is refused
		f, err := os.OpenFile(servingPath, os.O_RDWR, 0)
		if err != nil {
			return false
		}
		defer f.Close()
		return lockFile(f) != nil
	}
	if !mine() || !held() {
		t.Fatal("the server does not hold its files before anything happened")
	}
	for _, c := range []struct {
		name   string
		damage func()
	}{
		{"removed", func() { _ = os.Remove(servingPath) }},
		{"replaced", func() {
			other := filepath.Join(dir, "other")
			if err := os.WriteFile(other, nil, 0o640); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(other, servingPath); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		c.damage()
		svwWait(t, "SERVING "+c.name+" is made again and locked", func() bool { return mine() && held() })
		if refused := svwRefused(t, dir); !strings.Contains(refused, "192.0.2.10:8080") {
			t.Errorf("SERVING %s, a command: %s", c.name, refused)
		}
	}
	before := m.entryPath
	if err := os.Remove(before); err != nil {
		t.Fatal(err)
	}
	svwWait(t, "the entry is made again", func() bool { return mine() && m.entryPath != "" && svwEntryPathIs(m, before) })
	if raw := svgEntries(dir); !strings.Contains(raw, "192.0.2.10:8080") || !strings.Contains(raw, "4001") {
		t.Errorf("the new entry carries the record: %q", raw)
	}
	if !strings.Contains(log.text(), "level=WARN") || !strings.Contains(log.text(), "removed or replaced") {
		t.Errorf("the server warns when it makes its files again:\n%s", log.text())
	}
}

// svwEntryPathIs says that the entry of the server is not the one at path (the server made another).
func svwEntryPathIs(m *folderMark, path string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entryPath != path
}

// [REQ-1852]
// An entry that no server holds (the server crashed) blocks no one: the command that gets the folder removes it and tells what it was; an entry that a server holds stays.
func TestSvwAnEntryOfAServerThatCrashedIsRemovedByTheNextCommand(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	live := svwServer(t, dir, 4001, "192.0.2.10:8080", discardLog())
	stale := filepath.Join(dir, servingFile+".4242.1")
	if err := os.WriteFile(stale, []byte(`{"kind":"server","pid":4242,"addr":"192.0.2.12:8080"}`), 0o640); err != nil {
		t.Fatal(err)
	}
	live.release()
	m, left, err := takeMark(dir, servingRecord{Kind: holderCommand, PID: 4003, Command: "model apply"}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer m.release()
	if len(left) != 1 || left[0].PID != 4242 {
		t.Errorf("the command is told of the left entry: %+v", left)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the left entry is removed: %v", err)
	}
}

// [REQ-1852]
// "model apply" that changes nothing does not say that it wrote the folder; the one that changes something does.
func TestSvwNothingChangedIsNotSaidToBeWritten(t *testing.T) {
	d := modelWiring(t)
	dir := filepath.Join(t.TempDir(), "data")
	org := writeModelFile(t, orgModel)
	if code, out, errOut := modelCmd(t, d, "apply", "-file", org, "-data-dir", dir); code != exitOK || !strings.Contains(out, "wrote the data folder directly") {
		t.Fatalf("the first apply: %d\n%s%s", code, out, errOut)
	}
	code, out, errOut := modelCmd(t, d, "apply", "-file", org, "-data-dir", dir)
	if code != exitOK || !strings.Contains(out, "nothing changed") || strings.Contains(out, "wrote the data folder directly") {
		t.Fatalf("an apply that changes nothing: %d\n%s%s", code, out, errOut)
	}
}

// [REQ-1857]
// A server that starts removes the entries that no server holds (servers that crashed) and says so in the log, and leaves the entry of a server that lives; the entries do not
// gather in the folder.
func TestSvwAServerThatStartsRemovesTheEntriesOfServersThatEnded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	live := svwServer(t, dir, 4001, "192.0.2.10:8080", discardLog())
	stale := []string{filepath.Join(dir, servingFile+".4242.1"), filepath.Join(dir, servingFile+".4243.7")}
	for _, path := range stale {
		if err := os.WriteFile(path, []byte(`{"kind":"server","pid":4242,"addr":"192.0.2.12:8080"}`), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	log := &svwLog{}
	svwServer(t, dir, 4002, "192.0.2.11:8080", slog.New(slog.NewTextHandler(log, nil)))
	for _, path := range stale {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the entry of a server that ended is left: %s %v", path, err)
		}
	}
	if !sameFileAt(live.entry, live.entryPath) || len(entryPaths(dir)) != 2 {
		t.Errorf("the entries of the servers that live are not both there: %v", entryPaths(dir))
	}
	if text := log.text(); !strings.Contains(text, "removed what a praxium server that ended without letting go left") || !strings.Contains(text, "192.0.2.12:8080") {
		t.Errorf("the server says what it removed:\n%s", text)
	}
	if refused := svwRefused(t, dir); !strings.Contains(refused, "192.0.2.10:8080") || !strings.Contains(refused, "192.0.2.11:8080") {
		t.Errorf("a command is told of both servers: %s", refused)
	}
}

// [REQ-1857]
// Servers that start at the same moment sweep each other's entries while they make them: no server loses its entry to the sweep of another (an entry that is made and not locked
// yet is made again under another name).
func TestSvwServersThatStartTogetherKeepTheirEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	const servers, rounds = 4, 40
	var wg sync.WaitGroup
	for s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := range rounds {
				m, _, err := takeMark(dir, servingRecord{Kind: holderServer, PID: 5000 + s*1000 + r}, true)
				if err != nil {
					t.Errorf("server %d round %d: %v", s, r, err)
					return
				}
				if !sameFileAt(m.entry, m.entryPath) {
					t.Errorf("server %d round %d lost its entry to a sweep", s, r)
				}
				m.release()
			}
		}()
	}
	wg.Wait()
	if left := entryPaths(dir); len(left) != 0 {
		t.Errorf("entries are left: %v", left)
	}
}
