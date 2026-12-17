package main

import (
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// diskSpools keeps the sorted pieces of the spools of the derived datasets of a run in files of a directory of its own under dir (the temporary
// directory of the system when dir is empty), and deletes the directory when the receiving ends (ADR-0196). The operating system is known here and not in
// the core of the ingestion.
func diskSpools(dir string) ingest.SpoolFiles {
	return func() (ingest.SpoolStore, error) {
		if dir == "" {
			dir = os.TempDir()
		}
		made, err := os.MkdirTemp(dir, "praxium-derived-*")
		if err != nil {
			return nil, tmpDirError(dir, err)
		}
		return &diskSpool{dir: filepath.Clean(made)}, nil
	}
}

type diskSpool struct{ dir string }

func (d *diskSpool) Create() (ingest.SpoolPiece, error) {
	f, err := os.CreateTemp(d.dir, "spool-*.run")
	if err != nil {
		return nil, tmpDirError(d.dir, err)
	}
	return f, nil
}

func (d *diskSpool) Open(name string) (io.ReadCloser, error) { return os.Open(name) }

func (d *diskSpool) Remove(name string) { _ = os.Remove(name) }

func (d *diskSpool) Close() { _ = os.RemoveAll(d.dir) }

// checkSpoolDir makes and removes a directory in the directory the spools are made in (the temporary directory of the system when dir is empty),
// so that a server that cannot make one does not start (ADR-0238), and a command line run of a source with derived datasets does not begin (ADR-0250): a run
// with a join refinement would otherwise fail when its data arrives. The error says which directory, why, and how to mend it: for a server what to put in a
// Kubernetes manifest, for the command line which variable to set.
func checkSpoolDir(dir string) error {
	if dir == "" {
		dir = os.TempDir()
	}
	made, err := os.MkdirTemp(dir, "praxium-probe-*")
	if err != nil {
		return tmpDirError(dir, err)
	}
	return os.Remove(made)
}

// tmpDirError is the error of a temporary directory that cannot be written in, for the check before a run and for the run and the trial that meet it later: the
// code says it is the setting of the server (ingest.CodeTempDirUnwritable, class config), and the words say which directory, why, and how to mend it.
func tmpDirError(dir string, err error) error {
	return kernel.Errorf(ingest.CodeTempDirUnwritable, "praxium cannot write in its temporary directory %s (%v): the runs of a source with a join refinement need it. "+
		"Give it a writable temporary directory, or point TMPDIR at a directory it can write (on the command line: TMPDIR=/path praxium ...). On Kubernetes, with readOnlyRootFilesystem kept on, mount one:\n%s", dir, err, tmpVolumeHint)
}

// tmpVolumeHint is what the error of checkSpoolDir shows to put in the manifest of the server.
const tmpVolumeHint = `  volumeMounts:
    - {name: tmp, mountPath: /tmp}
  ...
  volumes:
    - name: tmp
      emptyDir: {sizeLimit: 1Gi}`

// compileAndCheck makes the plans and, when the source has a derived dataset, says before anything is opened that the temporary directory cannot be written
// in, as the server does when it starts (ADR-0250): a derived dataset keeps its sorted pieces in files there.
func (r *cliRun) compileAndCheck(mp ingest.Mapping) error {
	if err := r.compile(mp); err != nil {
		return err
	}
	if !r.hasDerived() {
		return nil
	}
	return checkSpoolDir(r.w.tmpDir)
}

// hasDerived says whether the source the command runs has a derived dataset (a refinement that changes the number of rows, or a link condition that looks
// at two rows made it): the plans have it, and the files of the source do not.
func (r *cliRun) hasDerived() bool {
	for _, p := range r.srcs.plans {
		if p.Source.ID == r.src.ID && slices.ContainsFunc(p.Source.Datasets, ingest.Dataset.Derived) {
			return true
		}
	}
	return false
}
