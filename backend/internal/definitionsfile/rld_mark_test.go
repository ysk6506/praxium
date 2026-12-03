package definitionsfile

import (
	"errors"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The test of the mark of the file a server reads to know whether the head may have moved (ADR-0162). It adds no helper and declares no
// method.

// [REQ-796]
// The mark of the folder is read without opening the file: "none" without the file, the same while nothing writes, another once a write
// puts a new file in place (here by another store of the same folder, as another process does). An open store gives the mark of the file
// as it is now, not as it read it, so a reader that kept the mark it read before opening knows it must read again. A disk that cannot say
// the mark is an error, never a mark.
func TestRldTheMarkOfTheFileChangesWithAWriteAndIsReadWithoutOpeningIt(t *testing.T) {
	disk := NewMemDisk()
	if mark, err := HeadMark(disk); err != nil || mark != "none" {
		t.Fatalf("a folder without the file: %q %v", mark, err)
	}
	writer := newService(t, open(t, disk))
	if _, err := writer.Apply(ctx, definitions.ApplyInput{Actor: alice, Changes: []definitions.Change{change("a", `{"x":1}`)}}); err != nil {
		t.Fatal(err)
	}
	reader := open(t, disk)
	first, err := HeadMark(disk)
	if err != nil || first == "none" || first == "" {
		t.Fatalf("the mark of the file: %q %v", first, err)
	}
	if again, err := reader.HeadMark(ctx); err != nil || again != first {
		t.Fatalf("the mark while nothing writes: %q %v, want %q", again, err, first)
	}
	disk.Fail["read"] = errors.New("the file is not read for a mark")
	if _, err := writer.Apply(ctx, definitions.ApplyInput{ExpectHead: 1, Actor: alice, Changes: []definitions.Change{change("b", `{"y":2}`)}}); err != nil {
		t.Fatal(err)
	}
	next, err := reader.HeadMark(ctx)
	if err != nil || next == first {
		t.Fatalf("the mark after a write by another store: %q %v, was %q", next, err, first)
	}
	if head, _ := reader.Head(ctx); head != 1 {
		t.Errorf("the open store read the head %d once; it is not read again for the mark", head)
	}
	delete(disk.Fail, "read")
	disk.Fail["mark"] = errors.New("no mark")
	if mark, err := HeadMark(disk); kernel.CodeOf(err) != kernel.CodeInternal || mark != "" {
		t.Errorf("a disk that cannot say the mark: %q %v", mark, err)
	}
}
