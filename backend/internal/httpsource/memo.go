package httpsource

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"sync"
)

// The answers of the requests of the datasets that read the same steps (ADR-0239): several datasets read their records from one read of the
// source, and the requests of that read are made once. A dataset that reads a step also asks for the steps before it, as the hidden datasets
// of its steps; their requests are the same requests, so the answer to one that has been made is kept for the others of this Reader, which is
// made for one run. An answer is kept only when it was read to its end, is one JSON value, and fits what the Reader may keep (memoMaxBytes
// all together); one that does not fit is asked for again, which costs a request and changes no record.

// memoMaxBytes is the most bytes of answers a Reader keeps, and memoMaxEntry the most one answer may have.
const statusOK = 200 // the one status whose answer is kept

const (
	memoMaxBytes = 32 << 20
	memoMaxEntry = 4 << 20
)

type memoEntry struct {
	status int
	header map[string][]string
	body   []byte
}

type memo struct {
	mu    sync.Mutex
	items map[string]*memoEntry
	bytes int
}

func newMemo() *memo { return &memo{items: map[string]*memoEntry{}} }

func (m *memo) get(key string) (*memoEntry, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.items[key]
	return e, ok
}

func (m *memo) put(key string, e *memoEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.items[key]; dup || m.bytes+len(e.body) > memoMaxBytes {
		return
	}
	m.items[key] = e
	m.bytes += len(e.body)
}

// memoKey says which answer a request is for: the method, the address, and the body it would send.
func memoKey(p plan) string {
	var b strings.Builder
	b.WriteString(p.method + " " + p.url.String())
	if p.tmpl != nil {
		raw, _ := json.Marshal(p.tmpl)
		b.Write(raw)
	}
	return b.String()
}

// fromMemo is the answer a request has already been given, as a reply with an open body.
func (rn *run) fromMemo(p plan) *reply {
	if !rn.useMemo || p.token {
		return nil
	}
	e, ok := rn.r.memo.get(memoKey(p))
	if !ok {
		return nil
	}
	rep := &reply{status: e.status, header: e.header, url: p.url, started: rn.r.cfg.Clock.Now(), ended: true, rc: io.NopCloser(bytes.NewReader(e.body))}
	rn.open = rep
	return rep
}

// keepAnswer makes the body of an answer one that keeps what is read of it, to put it in the memo when the reader has read it all.
func (rn *run) keepAnswer(p plan, rep *reply) {
	if !rn.useMemo || p.token || rep.status != statusOK || !jsonType(rep.header) {
		return
	}
	rep.rc = &memoTee{src: rep.rc, onClose: func(body []byte) {
		if json.Valid(body) {
			rn.r.memo.put(memoKey(p), &memoEntry{status: rep.status, header: rep.header, body: body})
		}
	}}
}

// memoTee copies what is read from a body, up to the most one answer may have.
type memoTee struct {
	src     io.ReadCloser
	buf     bytes.Buffer
	over    bool
	failed  bool
	onClose func(body []byte)
}

func (t *memoTee) Read(p []byte) (int, error) {
	n, err := t.src.Read(p)
	if n > 0 && !t.over {
		if t.buf.Len()+n > memoMaxEntry {
			t.over = true
			t.buf.Reset()
		} else {
			t.buf.Write(p[:n])
		}
	}
	if err != nil && err != io.EOF {
		t.failed = true
	}
	return n, err
}

func (t *memoTee) Close() error {
	if !t.over && !t.failed && t.onClose != nil {
		t.onClose(append([]byte(nil), t.buf.Bytes()...))
	}
	t.onClose = nil
	return t.src.Close()
}
