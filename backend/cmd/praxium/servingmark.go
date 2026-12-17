package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The mark of the data folder (ADR-0252). A server that serves a data folder holds a shared lock of the operating system on the file SERVING in it
// for as long as it runs (servers of two databases may serve one folder, so the lock is shared among them), and a command that writes the definitions of the folder
// directly holds the exclusive lock while it writes: it gets none while a server holds one, and a server gets none while a command writes. A command that finds the
// lock held by a server does not write: the change has to go through the server, where it is graded and approved. The system drops the lock when the process
// ends, however it ends, so a server that crashed blocks no one. The lock is on a file of the folder and not in the database because the folder is what
// the command writes, and a command has no connection to the database of a server.
//
// Every server also keeps an entry of its own in the folder, a file SERVING.<process>.<number> that it holds an exclusive lock on and that carries its record (process,
// address, start): the file SERVING is shared among the servers, so a record in it would be one server's word over the other's, and one that ends would clear the
// other's. An entry is a live claim while its lock is held; a command that gets the folder removes the entries whose lock is not held (a server that crashed) and says so.
// A server that starts removes the entries nobody holds as well, so that the folder does not gather them. A command names every live server in its refusal. The server looks at
// its two files twice a second, and when a person has removed or replaced one it makes it again and locks it again (servingwatch.go); a command that runs in the
// moment between the removal and the next look gets the folder, and that is the one window that is left (a folder says nothing of a server that ran a moment ago and has
// lost its files, so no command can tell it from a folder that no server serves).

// servingFile is the file of the folder that the mark is a lock on.
const servingFile = "SERVING"

// The kinds of the holder of the mark.
const (
	holderServer  = "server"
	holderCommand = "command"
)

// servingRecord is what the holder of the mark writes in the file, for the people who look into the folder and for the message a command that is refused gives.
type servingRecord struct {
	Kind    string `json:"kind"`
	PID     int    `json:"pid"`
	Addr    string `json:"addr,omitempty"`
	Command string `json:"command,omitempty"`
	Since   string `json:"since,omitempty"`
}

// folderMark is the mark a process holds. A command holds the file SERVING and writes its record in it; a server holds the file shared and has its own entry.
type folderMark struct {
	dir       string
	mu        sync.Mutex // the watcher and the end of the server both change the files
	file      *os.File
	entry     *os.File
	entryPath string
	rec       servingRecord
	stop      chan struct{}
	done      chan struct{}
}

// readServingRecord reads the record of the file; a file that has none (or is not readable as one) gives the zero record.
func readServingRecord(f *os.File) servingRecord {
	var rec servingRecord
	data, err := io.ReadAll(io.NewSectionReader(f, 0, 4096))
	if err != nil || json.Unmarshal(data, &rec) != nil {
		return servingRecord{}
	}
	return rec
}

// write puts the record in the file of the holder: the entry of a server, the file SERVING of a command.
func (m *folderMark) write() {
	data, err := json.Marshal(m.rec)
	if err != nil {
		return
	}
	f := m.file
	if m.entry != nil {
		f = m.entry
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt(data, 0)
}

// entryNumber makes the names of the entries of one process differ.
var entryNumber atomic.Int64

// makeEntry makes the entry of this server and holds the lock on it. A server that starts sweeps the entries nobody holds, and an entry that was just made is nobody's
// for the moment between its making and its lock: the sweep may take it, and then the entry is made again under another name.
func (m *folderMark) makeEntry() error {
	var last error
	for range 100 {
		path := filepath.Join(m.dir, fmt.Sprintf("%s.%d.%d", servingFile, m.rec.PID, entryNumber.Add(1)))
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o640)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := lockFile(f); err != nil {
			_ = f.Close() // a sweep holds the new file for the moment, and takes it
			last = err
			continue
		}
		if !sameFileAt(f, path) {
			_ = f.Close()
			continue
		}
		m.entry, m.entryPath = f, path
		m.write()
		return nil
	}
	if last != nil {
		return last
	}
	return errors.New("no free name for the entry of the server")
}

// entryPaths are the entries of the servers in the folder.
func entryPaths(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(dir, servingFile+".*"))
	sort.Strings(paths)
	return paths
}

// eachEntry opens every entry and says to visit whether the lock of it is held (a server lives) and what it records.
func eachEntry(dir string, visit func(path string, held bool, rec servingRecord)) {
	for _, path := range entryPaths(dir) {
		f, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		held := lockFile(f) != nil
		visit(path, held, readServingRecord(f))
		_ = f.Close() // the system lets the lock go with it
	}
}

// liveEntries are the records of the servers whose entry is locked.
func liveEntries(dir string) []servingRecord {
	var live []servingRecord
	eachEntry(dir, func(_ string, held bool, rec servingRecord) {
		if held && rec.PID != 0 {
			live = append(live, rec)
		}
	})
	return live
}

// sweepEntries removes the entries nobody holds, and gives their records. A command does it under the exclusive lock of SERVING, and a server that starts does it under
// the shared lock: an entry is removed only by the one that holds its lock, so the entry of a server that lives is never taken.
func sweepEntries(dir string) []servingRecord {
	var left []servingRecord
	eachEntry(dir, func(path string, held bool, rec servingRecord) {
		if held {
			return
		}
		_ = os.Remove(path)
		if rec.PID != 0 {
			left = append(left, rec)
		}
	})
	return left
}

// takeMark takes the mark of the folder, shared (a server, which also makes its entry) or exclusive (a command). When another process holds it, it gives the records of those
// holders with the error (CodeLocked): every live server, or the command that writes. When it takes it, it gives the records of the holders that ended without letting
// go (none when there are none), after it has removed what they left: a command removes the file SERVING's record and the entries, a server the entries.
func takeMark(dir string, rec servingRecord, shared bool) (*folderMark, []servingRecord, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot create the data folder")
	}
	f, err := os.OpenFile(filepath.Join(dir, servingFile), os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		return nil, nil, kernel.Wrap(filejournal.CodeIO, err, "cannot open the file "+servingFile)
	}
	lock := lockFile
	if shared {
		lock = lockFileShared
	}
	if err := lock(f); err != nil {
		holders := heldRecords(dir, f)
		_ = f.Close()
		return nil, holders, kernel.Wrap(filejournal.CodeLocked, err, "the data folder "+dir+" is held by another praxium")
	}
	m := &folderMark{dir: dir, file: f, rec: rec}
	if shared {
		if err := m.makeEntry(); err != nil {
			unlockFile(f)
			_ = f.Close()
			return nil, nil, kernel.Wrap(filejournal.CodeIO, err, "cannot make the entry of the server in the data folder")
		}
		return m, sweepEntries(dir), nil
	}
	// A server that lost the file SERVING still has its entry: the entries are looked at as well, so that a file that was removed leaves no gap.
	if live := liveEntries(dir); len(live) > 0 {
		unlockFile(f)
		_ = f.Close()
		return nil, live, kernel.Errorf(filejournal.CodeLocked, "the data folder %s is held by another praxium", dir)
	}
	var left []servingRecord
	if old := readServingRecord(f); old.PID != 0 {
		left = append(left, old)
	}
	left = append(left, sweepEntries(dir)...)
	m.write()
	return m, left, nil
}

// heldRecords says who holds the file SERVING, which refused its lock: the live servers by their entries, or what is written in the file (the command that writes).
func heldRecords(dir string, f *os.File) []servingRecord {
	if live := liveEntries(dir); len(live) > 0 {
		return live
	}
	if rec := readServingRecord(f); rec.PID != 0 {
		return []servingRecord{rec}
	}
	return nil
}

// listening records the address the server listens on.
func (m *folderMark) listening(addr string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rec.Addr = addr
	m.write()
}

// sameFileAt says that the open file is the file at the path now.
func sameFileAt(f *os.File, path string) bool {
	if f == nil {
		return false
	}
	open, err := f.Stat()
	if err != nil {
		return false
	}
	now, err := os.Stat(path)
	return err == nil && os.SameFile(open, now)
}

// release lets the mark go: a server removes its entry, a command empties the record when it is its own, and the lock goes.
func (m *folderMark) release() {
	if m == nil {
		return
	}
	m.endWatch()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.entry != nil {
		if sameFileAt(m.entry, m.entryPath) {
			_ = os.Remove(m.entryPath)
		}
		_ = m.entry.Close()
	} else if readServingRecord(m.file) == m.rec {
		_ = m.file.Truncate(0)
	}
	unlockFile(m.file)
	_ = m.file.Close()
}

// processID is the number of this process; the tests give another one to make a server of the same process look like another's.
func (w wiring) processID() int {
	if w.pid != nil {
		return w.pid()
	}
	return os.Getpid()
}

func (w wiring) nowText() string {
	if w.clock == nil {
		return ""
	}
	return w.clock.Now().UTC().Format(time.RFC3339)
}

// markWaitRounds is how many times of 200 milliseconds a server waits for a command that is writing the folder; the tests make it small.
var markWaitRounds = 50

// holdFolderForServer takes the mark of the folder the server serves and starts to watch it. A command that is writing the folder is waited for a few seconds. A folder that cannot be written is served as before (its definitions are read and not changed): the server says so and goes on.
func holdFolderForServer(o serveOptions, d wiring, log *slog.Logger) (*folderMark, error) {
	dir := modelFolder(o)
	if dir == "" {
		return nil, nil
	}
	rec := servingRecord{Kind: holderServer, PID: d.processID(), Since: d.nowText()}
	for waited := 0; ; waited++ {
		mark, held, err := takeMark(dir, rec, true)
		switch {
		case err == nil:
			for _, gone := range held {
				log.Info("removed what a praxium server that ended without letting go left in the data folder", slog.String("folder", dir), slog.Int("process", gone.PID), slog.String("address", markValue(gone.Addr)))
			}
			mark.watch(log)
			return mark, nil
		case kernel.CodeOf(err) != filejournal.CodeLocked:
			log.Warn("praxium cannot mark the data folder as served, so a command that writes the definitions directly is not kept from it", slog.String("error", err.Error()))
			return nil, nil
		case anyKind(held, holderCommand) && waited < markWaitRounds:
			time.Sleep(200 * time.Millisecond)
		default:
			return nil, kernel.Errorf(filejournal.CodeLocked, "praxium cannot start: %s. Start the server again when it has ended", heldBy(dir, held))
		}
	}
}

func anyKind(records []servingRecord, kind string) bool {
	for _, r := range records {
		if r.Kind == kind {
			return true
		}
	}
	return false
}

// heldBy says who holds the mark of the folder: every live server with its address, or the command that writes.
func heldBy(dir string, holders []servingRecord) string {
	if len(holders) == 0 {
		return fmt.Sprintf("the data folder %s is held by another praxium process", dir)
	}
	if len(holders) == 1 {
		return heldByOne(dir, holders[0])
	}
	var each []string
	for _, h := range holders {
		each = append(each, fmt.Sprintf("process %d, address %s, since %s", h.PID, markValue(h.Addr), markValue(h.Since)))
	}
	return fmt.Sprintf("the data folder %s is served by %d other praxium servers (%s)", dir, len(holders), strings.Join(each, "; "))
}

func heldByOne(dir string, h servingRecord) string {
	switch h.Kind {
	case holderServer:
		return fmt.Sprintf("the data folder %s is served by another praxium server (process %d, address %s, since %s)", dir, h.PID, markValue(h.Addr), markValue(h.Since))
	case holderCommand:
		return fmt.Sprintf("the data folder %s is being written by praxium %s (process %d)", dir, h.Command, h.PID)
	}
	return fmt.Sprintf("the data folder %s is held by another praxium process", dir)
}

func markValue(s string) string {
	if s == "" {
		return "not known"
	}
	return s
}
