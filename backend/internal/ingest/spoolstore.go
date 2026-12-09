package ingest

import (
	"bytes"
	"fmt"
	"io"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The place the spools of the derived datasets of one run keep their sorted pieces in (ADR-0196). The core does not know the operating system
// (REQ-001): the server gives it files (cmd/praxium), and without them the pieces are kept in memory, which is for tests and for the commands that run
// small sources, since then what a spool holds is not bounded by the size of a piece.

// SpoolFiles makes the place for the pieces of the spools of one run. The place is closed when the receiving ends.
type SpoolFiles func() (SpoolStore, error)

// SpoolStore is the place for the pieces of the spools of one run: Create makes a piece, Open reads a piece Create made (a piece is read once),
// Remove deletes one, and Close deletes what is left and the place itself.
type SpoolStore interface {
	Create() (SpoolPiece, error)
	Open(name string) (io.ReadCloser, error)
	Remove(name string)
	Close()
}

// SpoolPiece is a piece that is being written: Name tells how Open finds it after Close.
type SpoolPiece interface {
	io.WriteCloser
	Name() string
}

// MemorySpools keeps the pieces in memory. Left tells how many pieces were not removed, for a test that looks for what a run left behind.
type MemorySpools struct {
	mu     sync.Mutex
	pieces map[string][]byte
	seq    int
}

// Files is the SpoolFiles of the memory.
func (m *MemorySpools) Files() SpoolFiles {
	return func() (SpoolStore, error) { return &memSpoolStore{m: m}, nil }
}

// Left is how many pieces are kept now.
func (m *MemorySpools) Left() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.pieces)
}

type memSpoolStore struct{ m *MemorySpools }

type memSpoolPiece struct {
	bytes.Buffer
	st   *memSpoolStore
	name string
}

func (s *memSpoolStore) Create() (SpoolPiece, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	s.m.seq++
	return &memSpoolPiece{st: s, name: fmt.Sprintf("piece-%d", s.m.seq)}, nil
}

func (p *memSpoolPiece) Name() string { return p.name }

func (p *memSpoolPiece) Close() error {
	p.st.m.mu.Lock()
	defer p.st.m.mu.Unlock()
	if p.st.m.pieces == nil {
		p.st.m.pieces = map[string][]byte{}
	}
	p.st.m.pieces[p.name] = p.Bytes()
	return nil
}

func (s *memSpoolStore) Open(name string) (io.ReadCloser, error) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	b, ok := s.m.pieces[name]
	if !ok {
		return nil, kernel.Errorf(kernel.CodeInternal, "the spool has no piece %s", name)
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *memSpoolStore) Remove(name string) {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	delete(s.m.pieces, name)
}

func (s *memSpoolStore) Close() {}
