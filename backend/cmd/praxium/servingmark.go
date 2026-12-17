package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The mark of the data folder (ADR-0252). A server that serves a data folder holds a shared lock of the operating system on the file SERVING in it
// for as long as it runs (servers of two databases may serve one folder, so the lock is shared among them), and a command that writes the definitions of the folder
// directly holds the exclusive lock while it writes: it gets none while a server holds one, and a server gets none while a command writes. A command that finds the
// lock held by a server does not write: the change has to go through the server, where it is graded and approved. The system drops the lock when the process
// ends, however it ends, so a server that crashed blocks no one; what it wrote in the file stays and is only said (the record). The lock is on a file of
// the folder and not in the database because the folder is what the command writes, and a command has no connection to the database of a server.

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

// folderMark is the mark a process holds.
type folderMark struct {
	file *os.File
	rec  servingRecord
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

// write puts the record in the file.
func (m *folderMark) write() {
	data, err := json.Marshal(m.rec)
	if err != nil {
		return
	}
	_ = m.file.Truncate(0)
	_, _ = m.file.WriteAt(data, 0)
}

// takeMark takes the mark of the folder, shared (a server) or exclusive (a command). When another process holds it, it gives that holder's record with the error (CodeLocked); when it takes it, it gives
// the record that a holder that ended without letting go left (the zero record when there is none).
func takeMark(dir string, rec servingRecord, shared bool) (*folderMark, servingRecord, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, servingRecord{}, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot create the data folder")
	}
	f, err := os.OpenFile(filepath.Join(dir, servingFile), os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		return nil, servingRecord{}, kernel.Wrap(filejournal.CodeIO, err, "cannot open the file "+servingFile)
	}
	lock := lockFile
	if shared {
		lock = lockFileShared
	}
	if err := lock(f); err != nil {
		holder := readServingRecord(f)
		_ = f.Close()
		return nil, holder, kernel.Wrap(filejournal.CodeLocked, err, "the data folder "+dir+" is held by another praxium")
	}
	left := readServingRecord(f)
	m := &folderMark{file: f, rec: rec}
	m.write()
	return m, left, nil
}

// listening records the address the server listens on.
func (m *folderMark) listening(addr string) {
	if m == nil {
		return
	}
	m.rec.Addr = addr
	m.write()
}

// release lets the mark go. The record is emptied first when it is this holder's (another server that holds the shared lock may have written its own), so that
// what stays in the file is no one's claim.
func (m *folderMark) release() {
	if m == nil {
		return
	}
	if readServingRecord(m.file) == m.rec {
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

// holdFolderForServer takes the mark of the folder the server serves. A command that is writing the folder is waited for a few seconds. A folder that cannot be written is served as before (its definitions are read and not changed): the server says so and goes on.
func holdFolderForServer(o serveOptions, d wiring, log *slog.Logger) (*folderMark, error) {
	dir := modelFolder(o)
	if dir == "" {
		return nil, nil
	}
	rec := servingRecord{Kind: holderServer, PID: d.processID(), Since: d.nowText()}
	for waited := 0; ; waited++ {
		mark, left, err := takeMark(dir, rec, true)
		switch {
		case err == nil:
			return mark, nil
		case kernel.CodeOf(err) != filejournal.CodeLocked:
			log.Warn("praxium cannot mark the data folder as served, so a command that writes the definitions directly is not kept from it", slog.String("error", err.Error()))
			return nil, nil
		case left.Kind == holderCommand && waited < markWaitRounds:
			time.Sleep(200 * time.Millisecond)
		default:
			return nil, kernel.Errorf(filejournal.CodeLocked, "praxium cannot start: %s. Start the server again when it has ended", heldBy(dir, left))
		}
	}
}

// heldBy says who holds the mark of the folder.
func heldBy(dir string, h servingRecord) string {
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
