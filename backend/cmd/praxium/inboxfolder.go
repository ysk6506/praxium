package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// inboxFolder is the input folder of a server (-source-inbox, REQ-447, ADR-0200): the one folder the file sources of the definitions read from, by the plain
// file names the definitions give. A definition can reach nothing outside it: a name that holds a path is refused (ingest.FileNameProblem), and the open is
// bound to the folder by the standard library (os.Root), which refuses a link that leads out of it. The file must be a plain file, and a file that changes
// while it is read ends the dataset as not complete.
type inboxFolder struct {
	dir  string
	root *os.Root
}

// openInboxFolder opens the folder. It has to exist and to be a folder.
func openInboxFolder(dir string) (*inboxFolder, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot open the input folder")
	}
	return &inboxFolder{dir: dir, root: root}, nil
}

// Dir is where the folder is, as it was given.
func (b *inboxFolder) Dir() string { return b.dir }

// Close lets go of the folder.
func (b *inboxFolder) Close() error { return b.root.Close() }

// errInboxChanged is the error of a read of a file that changed while it was read.
var errInboxChanged = errors.New("the file changed while it was read")

// Open opens the file of the folder by its name (a filesource.Opener).
func (b *inboxFolder) Open(name string) (io.ReadCloser, error) {
	if reason := ingest.FileNameProblem(name); reason != "" {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the file name %s", reason)
	}
	f, err := b.root.Open(name)
	if err != nil {
		return nil, kernel.Errorf(kernel.CodeNotFound, "the input folder has no file of that name that can be read")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the input folder has no plain file of that name (a folder, a pipe or a device is not read)")
	}
	return &steadyFile{f: f, size: info.Size(), mod: info.ModTime()}, nil
}

// steadyFile is a file that says it changed, when its size or its time of change is not what it was when it was opened, once its end is read.
type steadyFile struct {
	f    *os.File
	size int64
	mod  time.Time
}

func (s *steadyFile) Read(p []byte) (int, error) {
	n, err := s.f.Read(p)
	if err == io.EOF {
		if info, serr := s.f.Stat(); serr != nil || info.Size() != s.size || !info.ModTime().Equal(s.mod) {
			return n, errInboxChanged
		}
	}
	return n, err
}

func (s *steadyFile) Close() error { return s.f.Close() }

// inboxFile is a plain file of the folder: what a person writing a source can name.
type inboxFile struct {
	Name     string
	Size     int64
	Modified time.Time
}

// inboxMaxListed is the most files List gives.
const inboxMaxListed = 1000

// List gives the plain files of the folder (not its subfolders), by name, up to inboxMaxListed. A file whose name no definition could give is left out.
func (b *inboxFolder) List() ([]inboxFile, error) {
	d, err := b.root.Open(".")
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "cannot read the input folder")
	}
	defer d.Close()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "cannot read the input folder")
	}
	var out []inboxFile
	for _, e := range entries {
		if ingest.FileNameProblem(e.Name()) != "" || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Mode().Type() != fs.FileMode(0) {
			continue
		}
		out = append(out, inboxFile{Name: e.Name(), Size: info.Size(), Modified: info.ModTime().UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) > inboxMaxListed {
		out = out[:inboxMaxListed]
	}
	return out, nil
}
