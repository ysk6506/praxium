package main

import (
	"io"
	"os"
	"testing"
)

// [REQ-115]
// The disk spools keep a piece in a file of a directory of the run, give it back as it was written, and leave no directory behind when they are closed.
func TestDiskSpoolsKeepPiecesInFilesAndLeaveNothingBehind(t *testing.T) {
	base := t.TempDir()
	store, err := diskSpools(base)()
	if err != nil {
		t.Fatal(err)
	}
	piece, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := piece.Write([]byte("sorted rows")); err != nil {
		t.Fatal(err)
	}
	if err := piece.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := store.Open(piece.Name())
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != "sorted rows" {
		t.Fatalf("the piece reads back as %q", got)
	}
	if dirs, _ := os.ReadDir(base); len(dirs) != 1 {
		t.Fatalf("the run has %d directories", len(dirs))
	}
	store.Remove(piece.Name())
	if _, err := store.Open(piece.Name()); err == nil {
		t.Fatal("a removed piece can be read")
	}
	store.Close()
	if left, _ := os.ReadDir(base); len(left) != 0 {
		t.Fatalf("%d entries are left", len(left))
	}
}
