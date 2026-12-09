package ingest

import (
	"bufio"
	"container/heap"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The spool of a derived dataset (ADR-0196): rows put in one at a time and read back in the order of (sort, key, cells), with the memory it takes
// bounded by the size of one sorted piece and never by the number of rows. Rows are sorted in memory until the piece is as big as its limits allow,
// the piece is written to a file of the directory of the spool, and reading merges the files. What a state of one key needs (the rows of the
// other side of a join that have a key) is then a stretch of rows read one after another. The files are the run's own and are deleted when the
// receiving ends; nothing of a spool is kept, since a receiving that stops begins again from its first page.

// Default sizes of a sorted piece of a spool: the rows and the bytes of the cells, whichever is reached first.
const (
	DefaultSpoolRows  = 50_000
	DefaultSpoolBytes = 32 << 20
)

// spoolRec is one row in a spool: what it is ordered by, its natural key, and its cells in the order of the columns of its side. seq is the place of the
// row in what was put in; it is kept in memory only and breaks the tie of two rows that are the same in everything else (the later one is the one
// that is used when a dataset gave a key twice).
type spoolRec struct {
	sort  string
	key   string
	cells []string
	seq   int64
}

func (a spoolRec) size() int {
	n := len(a.sort) + len(a.key) + 48
	for _, c := range a.cells {
		n += len(c) + 16
	}
	return n
}

// cmpRec orders records by sort, then by key, then by the cells, then by the place they came in.
func cmpRec(a, b spoolRec) int {
	if c := strings.Compare(a.sort, b.sort); c != 0 {
		return c
	}
	if c := strings.Compare(a.key, b.key); c != 0 {
		return c
	}
	if c := slices.Compare(a.cells, b.cells); c != 0 {
		return c
	}
	switch {
	case a.seq < b.seq:
		return -1
	case a.seq > b.seq:
		return 1
	}
	return 0
}

// spool is an external sort of records.
type spool struct {
	dir      string
	maxRows  int
	maxBytes int
	buf      []spoolRec
	bytes    int
	runs     []string
	rows     int64
	written  int64
	seq      int64
	// onWrite is told the bytes of a piece written to disk before it is written, and can refuse it (the budget of the run, StageLimitError).
	onWrite func(n int64) error
}

// newSpool makes a spool that keeps its files in dir; limits of 0 are the defaults.
func newSpool(dir string, rows, bytes int) *spool {
	if rows <= 0 {
		rows = DefaultSpoolRows
	}
	if bytes <= 0 {
		bytes = DefaultSpoolBytes
	}
	return &spool{dir: dir, maxRows: rows, maxBytes: bytes}
}

// add puts one record in. The record's cells are kept, not copied: the caller gives a slice it does not use again.
func (s *spool) add(sortKey, key string, cells []string) error {
	s.seq++
	rec := spoolRec{sort: sortKey, key: key, cells: cells, seq: s.seq}
	s.buf = append(s.buf, rec)
	s.bytes += rec.size()
	s.rows++
	if len(s.buf) >= s.maxRows || s.bytes >= s.maxBytes {
		return s.flush()
	}
	return nil
}

func (s *spool) sortBuf() {
	slices.SortFunc(s.buf, cmpRec)
}

// flush writes the sorted piece in memory to a file of its own.
func (s *spool) flush() error {
	if len(s.buf) == 0 {
		return nil
	}
	s.sortBuf()
	f, err := os.CreateTemp(s.dir, "spool-*.run")
	if err != nil {
		return kernel.Errorf(kernel.CodeInternal, "the spool of a derived dataset could not make a file: %v", err)
	}
	w := bufio.NewWriterSize(f, 1<<16)
	var n int64
	var head [binary.MaxVarintLen64]byte
	put := func(text string) {
		k := binary.PutUvarint(head[:], uint64(len(text)))
		_, _ = w.Write(head[:k])
		_, _ = w.WriteString(text)
		n += int64(k + len(text))
	}
	for _, r := range s.buf {
		put(r.sort)
		put(r.key)
		k := binary.PutUvarint(head[:], uint64(len(r.cells)))
		_, _ = w.Write(head[:k])
		n += int64(k)
		for _, c := range r.cells {
			put(c)
		}
		k = binary.PutUvarint(head[:], uint64(r.seq))
		_, _ = w.Write(head[:k])
		n += int64(k)
	}
	if s.onWrite != nil {
		if err := s.onWrite(n); err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
			return err
		}
	}
	err = w.Flush()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return kernel.Errorf(kernel.CodeInternal, "the spool of a derived dataset could not write a file: %v", err)
	}
	s.runs = append(s.runs, f.Name())
	s.written += n
	s.buf, s.bytes = s.buf[:0], 0
	return nil
}

// recSource gives records in order; next says false at the end.
type recSource interface {
	next() (spoolRec, bool, error)
	close()
}

// open gives the records in order. The spool is not added to after this and is read once.
func (s *spool) open() (recSource, error) {
	if len(s.runs) == 0 {
		s.sortBuf()
		return &memSource{recs: s.buf}, nil
	}
	if err := s.flush(); err != nil {
		return nil, err
	}
	m := &mergeSource{}
	for _, name := range s.runs {
		f, err := os.Open(name)
		if err != nil {
			m.close()
			return nil, kernel.Errorf(kernel.CodeInternal, "the spool of a derived dataset could not read a file: %v", err)
		}
		fr := &fileSource{f: f, r: bufio.NewReaderSize(f, 1<<16)}
		m.files = append(m.files, fr)
		if err := m.push(fr); err != nil {
			m.close()
			return nil, err
		}
	}
	return m, nil
}

// remove deletes the files of the spool.
func (s *spool) remove() {
	for _, name := range s.runs {
		_ = os.Remove(name)
	}
	s.runs, s.buf = nil, nil
}

type memSource struct {
	recs []spoolRec
	at   int
}

func (m *memSource) next() (spoolRec, bool, error) {
	if m.at >= len(m.recs) {
		return spoolRec{}, false, nil
	}
	m.at++
	return m.recs[m.at-1], true, nil
}

func (m *memSource) close() {}

type fileSource struct {
	f *os.File
	r *bufio.Reader
}

func (f *fileSource) text() (string, error) {
	n, err := binary.ReadUvarint(f.r)
	if err != nil {
		return "", err
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(f.r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func (f *fileSource) next() (spoolRec, bool, error) {
	var rec spoolRec
	var err error
	if rec.sort, err = f.text(); err != nil {
		if errors.Is(err, io.EOF) {
			return spoolRec{}, false, nil
		}
		return spoolRec{}, false, spoolReadErr(err)
	}
	if rec.key, err = f.text(); err != nil {
		return spoolRec{}, false, spoolReadErr(err)
	}
	n, err := binary.ReadUvarint(f.r)
	if err != nil {
		return spoolRec{}, false, spoolReadErr(err)
	}
	rec.cells = make([]string, n)
	for i := range rec.cells {
		if rec.cells[i], err = f.text(); err != nil {
			return spoolRec{}, false, spoolReadErr(err)
		}
	}
	seq, err := binary.ReadUvarint(f.r)
	if err != nil {
		return spoolRec{}, false, spoolReadErr(err)
	}
	rec.seq = int64(seq)
	return rec, true, nil
}

func (f *fileSource) close() { _ = f.f.Close() }

func spoolReadErr(err error) error {
	return kernel.Errorf(kernel.CodeInternal, "the spool of a derived dataset is cut short: %v", err)
}

// mergeSource merges the files of a spool by a heap of their first records.
type mergeSource struct {
	files []*fileSource
	h     mergeHeap
}

type mergeItem struct {
	rec spoolRec
	src *fileSource
}

type mergeHeap []mergeItem

func (h mergeHeap) Len() int           { return len(h) }
func (h mergeHeap) Less(i, j int) bool { return cmpRec(h[i].rec, h[j].rec) < 0 }
func (h mergeHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *mergeHeap) Push(x any)        { *h = append(*h, x.(mergeItem)) }
func (h *mergeHeap) Pop() any {
	old := *h
	it := old[len(old)-1]
	*h = old[:len(old)-1]
	return it
}

func (m *mergeSource) push(f *fileSource) error {
	rec, ok, err := f.next()
	if err != nil {
		return err
	}
	if ok {
		heap.Push(&m.h, mergeItem{rec: rec, src: f})
	}
	return nil
}

func (m *mergeSource) next() (spoolRec, bool, error) {
	if len(m.h) == 0 {
		return spoolRec{}, false, nil
	}
	top := heap.Pop(&m.h).(mergeItem)
	if err := m.push(top.src); err != nil {
		return spoolRec{}, false, err
	}
	return top.rec, true, nil
}

func (m *mergeSource) close() {
	for _, f := range m.files {
		f.close()
	}
}

// peeked is a source that can be looked at one record ahead.
type peeked struct {
	src  recSource
	cur  spoolRec
	have bool
	done bool
	err  error
}

func newPeeked(src recSource) *peeked {
	p := &peeked{src: src}
	p.advance()
	return p
}

func (p *peeked) advance() {
	if p.done {
		return
	}
	rec, ok, err := p.src.next()
	if err != nil {
		p.err, p.done, p.have = err, true, false
		return
	}
	p.cur, p.have, p.done = rec, ok, !ok
}

// head is the record that is next, when there is one.
func (p *peeked) head() (spoolRec, bool) { return p.cur, p.have }

// take gives the record that is next and moves on.
func (p *peeked) take() spoolRec {
	rec := p.cur
	p.advance()
	return rec
}

// tempSpoolDir makes the directory a run's spools keep their files in.
func tempSpoolDir(base string) (string, error) {
	if base == "" {
		base = os.TempDir()
	}
	dir, err := os.MkdirTemp(base, "praxium-derived-*")
	if err != nil {
		return "", kernel.Errorf(kernel.CodeInternal, "the receiving could not make a directory for the spools of the derived datasets: %v", err)
	}
	return filepath.Clean(dir), nil
}
