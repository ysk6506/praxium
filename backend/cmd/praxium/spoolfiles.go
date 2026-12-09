package main

import (
	"io"
	"os"
	"path/filepath"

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
			return nil, kernel.Errorf(kernel.CodeInternal, "no directory for the spools: %v", err)
		}
		return &diskSpool{dir: filepath.Clean(made)}, nil
	}
}

type diskSpool struct{ dir string }

func (d *diskSpool) Create() (ingest.SpoolPiece, error) {
	f, err := os.CreateTemp(d.dir, "spool-*.run")
	if err != nil {
		return nil, kernel.Errorf(kernel.CodeInternal, "the spool of a derived dataset could not make a file: %v", err)
	}
	return f, nil
}

func (d *diskSpool) Open(name string) (io.ReadCloser, error) { return os.Open(name) }

func (d *diskSpool) Remove(name string) { _ = os.Remove(name) }

func (d *diskSpool) Close() { _ = os.RemoveAll(d.dir) }
