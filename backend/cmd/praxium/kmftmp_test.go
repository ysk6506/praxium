package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestKmfServerHasAWritableVolumeForItsTemporaryFiles: the root file system of the server is read-only, and a run of a source with a join refinement
// sorts its rows in files in the temporary directory (ADR-0238, checkSpoolDir), so the manifest of the server mounts a volume there that is not
// read-only, is kept on the disk (a volume in memory is counted in the memory the container may use), and has a size limit, so a run that fills it
// evicts the pod and not the node. The header of the Containerfile says the image writes there too.
//
// [REQ-1427] [REQ-1824]
func TestKmfServerHasAWritableVolumeForItsTemporaryFiles(t *testing.T) {
	pod, c := kmfFind(t, "base/statefulset.yaml", "praxium")
	dir := "/tmp"
	for _, e := range c.kmfSeq("env") {
		if e.kmfStr("name") == "TMPDIR" {
			dir = e.kmfStr("value")
		}
	}
	m := kmfMountOf(c, dir)
	if m == nil {
		t.Fatalf("the server container has no volume mounted at its temporary directory %s: a run with a join refinement could not sort its rows", dir)
	}
	if m.kmfStr("readOnly") == "true" {
		t.Errorf("the volume at %s is read-only", dir)
	}
	if got := m.kmfStr("mountPath"); got != dir && !strings.HasPrefix(dir, got+"/") {
		t.Errorf("the volume is mounted at %s, not at the temporary directory %s", got, dir)
	}
	v := kmfVolume(pod, m.kmfStr("name"))
	switch {
	case v == nil || v.kmfAt("emptyDir") == nil:
		t.Errorf("the volume %q of the temporary directory is not an emptyDir", m.kmfStr("name"))
	case v.kmfStr("emptyDir", "medium") == "Memory":
		t.Errorf("the volume %q of the temporary directory is in memory, which the memory limit of the container pays for", m.kmfStr("name"))
	case v.kmfStr("emptyDir", "sizeLimit") == "":
		t.Errorf("the volume %q of the temporary directory has no sizeLimit", m.kmfStr("name"))
	}
	if got := c.kmfStr("securityContext", "readOnlyRootFilesystem"); got != "true" {
		t.Errorf("the root file system of the server is not read-only (%q): the volume is the way to write, not a reason to open it", got)
	}
	head, err := os.ReadFile(filepath.Join(repoRoot(t), "Containerfile"))
	if err != nil {
		t.Fatal(err)
	}
	header := strings.Join(strings.Fields(strings.ReplaceAll(strings.SplitN(string(head), "\nFROM ", 2)[0], "#", " ")), " ")
	if !strings.Contains(header, "a volume for temporary files at "+dir) {
		t.Error("the header of the Containerfile does not say that the image writes to a volume for temporary files")
	}
}
