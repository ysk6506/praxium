package main

import (
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The guard of the commands that write the definitions of a data folder directly (ADR-0252): "ingest import", "ingest run" with -source and -mapping, "model apply"
// and "definitions revert". A folder that a server serves is not written behind it: the change goes through the server, as a proposal that is graded and approved.
// A folder with no server (the first install, a machine that has none) is written, and the command says so; the definitions auditor records the write.

// directWrite is what a command that writes a folder directly holds from its start to its end.
type directWrite struct {
	unlock func() error
	mark   *folderMark
}

// release lets go of the lock of the folder, then of its mark.
func (h directWrite) release() {
	if h.unlock != nil {
		_ = h.unlock()
	}
	h.mark.release()
}

// directWriteOf is what a command says of its direct write: its name, what the person does instead when a server serves the folder (fix), whether the notes are kept
// out of the output (quiet: --json) and how the error of a folder that another process has locked for a moment is told (busy).
type directWriteOf struct {
	command, fix string
	quiet        bool
	busy         func(error) error
}

// lockForDirectWrite takes the mark of the folder and then its lock. A mark held by the process itself is its own (a server and a command of one process: the tests),
// and is not taken again. A refusal names every live server of the folder.
func lockForDirectWrite(disk defDisk, w wiring, out io.Writer, c directWriteOf) (directWrite, error) {
	command, fix, quiet, busy := c.command, c.fix, c.quiet, c.busy
	mark, left, err := takeMark(disk.dir, servingRecord{Kind: holderCommand, PID: w.processID(), Command: command, Since: w.nowText()}, false)
	switch {
	case err == nil:
		if !quiet {
			for _, l := range left {
				fmt.Fprintln(out, staleNote(disk.dir, l))
			}
		}
	case kernel.CodeOf(err) != filejournal.CodeLocked:
		return directWrite{}, err
	case holdsOwn(left, w.processID()):
		mark = nil
	case anyKind(left, holderServer):
		return directWrite{}, kernel.Errorf(filejournal.CodeLocked, "%s. Writing the folder behind it would skip the risk grade and the approval it asks of every change, so this command does not. %s", heldBy(disk.dir, left), fix)
	default:
		return directWrite{}, kernel.Errorf(filejournal.CodeLocked, "%s. Run the command again when it has ended", heldBy(disk.dir, left))
	}
	unlock, err := disk.Lock()
	if err != nil {
		mark.release()
		return directWrite{}, busy(err)
	}
	return directWrite{unlock: unlock, mark: mark}, nil
}

// holdsOwn says that one of the holders is this process.
func holdsOwn(holders []servingRecord, pid int) bool {
	for _, h := range holders {
		if h.PID != 0 && h.PID == pid {
			return true
		}
	}
	return false
}

// staleNote says what a server that ended without letting go left in the folder: the system dropped its lock, so it holds nothing.
func staleNote(dir string, left servingRecord) string {
	line := fmt.Sprintf("note: the folder %s holds the record of a praxium %s (process %d, address %s) that is not running any more; it holds nothing, so this command goes on",
		dir, left.Kind, left.PID, markValue(left.Addr))
	if !lockDropsAtExit {
		line += ". If it is running, stop it first"
	}
	return line
}

// serverFix is what a person does to change the definitions of a folder a server serves, for the commands that can send a proposal to it.
func serverFix(command, args string) string {
	return fmt.Sprintf("Name the server instead of the folder (praxium %s -endpoint <the address it listens on> -token <token> %s, without -data-dir): the change goes to it as a proposal.", command, args)
}
