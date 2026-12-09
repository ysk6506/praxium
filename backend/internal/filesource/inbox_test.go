package filesource_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/filesource"
)

func inboxWith(t *testing.T) (string, *filesource.Inbox) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "racks.csv"), []byte("id,name\nRK-1,a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := filesource.OpenInbox(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close() })
	return dir, in
}

// [REQ-447] A file of the input folder is read by its plain name; a name that holds a path, a hidden file, a folder and a link that leads out of the
// folder are not read, and what the folder lists is its plain files.
func TestInboxReadsPlainNamesOfItsFilesAndNothingOutsideIt(t *testing.T) {
	dir, in := inboxWith(t)
	f, err := in.Open("racks.csv")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := io.ReadAll(f); string(got) != "id,name\nRK-1,a\n" {
		t.Fatalf("%q", got)
	}
	_ = f.Close()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(dir, "link.csv"))
	_ = os.Mkdir(filepath.Join(dir, "sub"), 0o750)
	_ = os.WriteFile(filepath.Join(dir, ".hidden"), []byte("x"), 0o600)
	for _, name := range []string{"../racks.csv", "sub/racks.csv", filepath.Join(dir, "racks.csv"), "link.csv", "sub", ".hidden", "", "nothing.csv", `a\b`} {
		if r, err := in.Open(name); err == nil {
			_ = r.Close()
			t.Errorf("the name %q was opened", name)
		}
	}
	files, err := in.List()
	if err != nil || len(files) != 1 || files[0].Name != "racks.csv" || files[0].Size != 15 {
		t.Fatalf("the plain files of the folder: %+v %v", files, err)
	}
}

// [REQ-447] A file that changes while it is read says so at its end, so that the dataset is not complete.
func TestInboxFileThatChangesWhileItIsReadSaysSo(t *testing.T) {
	dir, in := inboxWith(t)
	f, err := in.Open("racks.csv")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	buf := make([]byte, 4)
	if _, err := f.Read(buf); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "racks.csv"), []byte("id,name\nRK-1,a\nRK-2,b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(f); !errors.Is(err, filesource.ErrChanged) {
		t.Fatalf("%v", err)
	}
}
