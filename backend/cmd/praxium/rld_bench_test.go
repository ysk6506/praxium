package main

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/definitionsfile"
)

// The measurement of ADR-0162: what reading the mark of the head of the definitions costs against reading the head, for a definition store
// of 100, 1,000 and 5,000 items. A benchmark, so a plain `go test` does not run it:
//
//	go test ./cmd/praxium -run '^$' -bench BenchmarkRld -benchtime 20x -benchmem
//
// The items are of a kind the server does not read, of about 300 bytes each, so the reading of the head is the opening of the file and the
// effective hash of the set (the bundle of the standard model with no organization property and no source).

// rldFolderOf is a data folder whose definition store has n items in its head.
func rldFolderOf(b *testing.B, n int) string {
	b.Helper()
	dir := filepath.Join(b.TempDir(), "data")
	disk, err := openDefinitionsDisk(dir, false)
	if err != nil {
		b.Fatal(err)
	}
	store, err := definitionsfile.Open(disk)
	if err != nil {
		b.Fatal(err)
	}
	d := wiring{deps: fixedDeps()}
	svc, err := definitions.New(definitions.Config{Store: store, Clock: d.clock, IDs: d.ids})
	if err != nil {
		b.Fatal(err)
	}
	changes := make([]definitions.Change, 0, n)
	for i := range n {
		body, err := json.Marshal(map[string]any{"id": fmt.Sprintf("note_%05d", i), "text": strings.Repeat("synthetic text of a note ", 10)})
		if err != nil {
			b.Fatal(err)
		}
		changes = append(changes, definitions.Change{Kind: "rld_note", Name: fmt.Sprintf("note_%05d", i), SchemaVersion: 1, Body: body})
	}
	if _, err := svc.Apply(context.Background(), definitions.ApplyInput{Actor: definitions.Actor{ID: "bench"}, Changes: changes}); err != nil {
		b.Fatal(err)
	}
	return dir
}

func BenchmarkRldTheMarkAndTheReadingOfTheHead(b *testing.B) {
	for _, n := range []int{100, 1000, 5000} {
		dir := rldFolderOf(b, n)
		disk, err := openDefinitionsDisk(dir, true)
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("mark/%d", n), func(b *testing.B) {
			for b.Loop() {
				if _, err := definitionsfile.HeadMark(disk); err != nil {
					b.Fatal(err)
				}
			}
		})
		r := heldReader{dir: dir, d: fixedDeps()}
		b.Run(fmt.Sprintf("read/%d", n), func(b *testing.B) {
			for b.Loop() {
				if got, err := r.read(context.Background()); err != nil || got.setNo != 1 {
					b.Fatalf("the head: %v", err)
				}
			}
		})
	}
}
