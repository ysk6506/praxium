package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1426]
func TestAServerThatCannotWriteInItsTemporaryDirectoryDoesNotStartAndSaysWhatToMount(t *testing.T) {
	if err := checkSpoolDir(t.TempDir()); err != nil {
		t.Errorf("a directory that can be written in is refused: %v", err)
	}
	gone := filepath.Join(t.TempDir(), "gone", "tmp")
	err := checkSpoolDir(gone)
	if err == nil {
		t.Fatal("a directory that is not there is taken")
	}
	if kernel.CodeOf(err) != ingest.CodeTempDirUnwritable {
		t.Errorf("the code of the refusal is %s", kernel.CodeOf(err))
	}
	for _, want := range []string{gone, "emptyDir", "mountPath: /tmp", "readOnlyRootFilesystem"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q:\n%v", want, err)
		}
	}
}
