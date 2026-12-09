package ingest

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

// [REQ-115]
// A spool gives the rows back in order whatever order they came in and however many pieces they were written in, holds no more than a piece in memory, and leaves
// no file behind.
func TestDerivedSpoolGivesRowsInOrderFromManyPiecesAndLeavesNoFile(t *testing.T) {
	files := &MemorySpools{}
	store, _ := files.Files()()
	rnd := newDvRnd(7)
	sp := newSpool(store, 50, 0)
	var want []string
	most := 0
	for i := 0; i < 1000; i++ {
		key := fmt.Sprintf("k%04d", rnd.Intn(300))
		want = append(want, key+"|"+fmt.Sprint(i))
		if err := sp.add(key[:3], key, []string{fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
		most = max(most, len(sp.buf))
	}
	if most > 50 {
		t.Fatalf("the spool held %d rows in memory, the piece is 50", most)
	}
	if len(sp.runs) < 19 {
		t.Fatalf("%d pieces for 1000 rows of 50", len(sp.runs))
	}
	src, err := sp.open()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var last spoolRec
	for n := 0; ; n++ {
		r, ok, err := src.next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		if n > 0 && cmpRec(last, r) > 0 {
			t.Fatalf("%v came after %v", r, last)
		}
		last = r
		got = append(got, r.key+"|"+r.cells[0])
	}
	src.close()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatal("the rows that came out are not the rows that went in")
	}
	sp.remove()
	if left := files.Left(); left != 0 {
		t.Fatalf("%d pieces are left", left)
	}
}

// [REQ-115]
// The bytes a spool writes are counted against the stage limit of the run, and a piece that would go over it is not written.
func TestDerivedSpoolIsRefusedByTheBudgetBeforeItWritesTooMuch(t *testing.T) {
	files := &MemorySpools{}
	store, _ := files.Files()()
	budget := &stageBudget{limit: 500}
	sp := newSpool(store, 5, 0)
	sp.onWrite = budget.addBytes
	var err error
	for i := 0; i < 100 && err == nil; i++ {
		err = sp.add("s", fmt.Sprint(i), []string{"0123456789"})
	}
	var limit *StageLimitError
	if !errors.As(err, &limit) {
		t.Fatalf("%v", err)
	}
	if budget.used > 500 {
		t.Fatalf("%d bytes were written, the limit is 500", budget.used)
	}
	sp.remove()
	if left := files.Left(); left != 0 {
		t.Fatalf("%d pieces are left", left)
	}
}
