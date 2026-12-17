package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// The server looks at the files of its mark (ADR-0252). A person (or a tool that cleans a folder) may remove SERVING or put another file in its place; the lock the server holds is
// then on a file nobody opens by that name, and a command that writes the definitions directly would get the folder. So the server looks every half second (two reads of
// the status of a file), and when a file is gone or is another file it makes it again, locks it again and says so in the log. What is left is the time between the removal and
// the next look: a command that starts in it gets the folder, and a folder holds nothing that tells a server that ran a moment ago from none, so the command cannot refuse it.

// markWatchEvery is how often a server looks at the files of its mark; the tests make it short.
var markWatchEvery = 500 * time.Millisecond

// watch starts the look of a server at the files of its mark; release ends it. A command's mark is not watched: it holds the folder for a moment.
func (m *folderMark) watch(log *slog.Logger) {
	if m == nil || m.entry == nil {
		return
	}
	m.stop, m.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(m.done)
		tick := time.NewTicker(markWatchEvery)
		defer tick.Stop()
		for {
			select {
			case <-m.stop:
				return
			case <-tick.C:
				m.check(log)
			}
		}
	}()
}

// endWatch ends the look and waits for it.
func (m *folderMark) endWatch() {
	if m.stop == nil {
		return
	}
	close(m.stop)
	<-m.done
	m.stop = nil
}

// check makes again what is gone or replaced.
func (m *folderMark) check(log *slog.Logger) {
	m.mu.Lock()
	defer m.mu.Unlock()
	path := filepath.Join(m.dir, servingFile)
	if !sameFileAt(m.file, path) {
		m.relock(path, log)
	}
	if !sameFileAt(m.entry, m.entryPath) {
		m.remakeEntry(log)
	}
}

// relock opens the file SERVING by its name and takes the shared lock on it, and lets the file that was removed go. When a command holds the new file the server tries
// again at the next look.
func (m *folderMark) relock(path string, log *slog.Logger) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o640)
	if err == nil {
		err = lockFileShared(f)
		if err != nil {
			_ = f.Close()
		}
	}
	if err != nil {
		log.Warn("the file SERVING of the data folder is gone or was replaced while this server runs, and it cannot be locked again yet; it is tried again",
			slog.String("folder", m.dir), slog.String("error", err.Error()))
		return
	}
	log.Warn("the file SERVING of the data folder was removed or replaced while this server runs; it is made again and locked again, so that a command that writes the definitions directly is still kept from the folder",
		slog.String("folder", m.dir))
	_ = m.file.Close()
	m.file = f
}

// remakeEntry makes the entry of the server again under a new name.
func (m *folderMark) remakeEntry(log *slog.Logger) {
	old := m.entry
	if err := m.makeEntry(); err != nil {
		log.Warn("the entry of this server in the data folder is gone and cannot be made again yet; it is tried again", slog.String("folder", m.dir), slog.String("error", err.Error()))
		return
	}
	log.Warn("the entry of this server in the data folder was removed or replaced while it runs; it is made again", slog.String("folder", m.dir), slog.String("entry", filepath.Base(m.entryPath)))
	_ = old.Close()
}
