package events

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The limits of the log when the configuration gives none. Both are assumptions to measure in the closed beta (agent-integration.md 11).
const (
	DefaultMaxEvents = 10_000
	DefaultMaxAge    = 24 * time.Hour
)

// Resource is what an event points at: the type of the resource as its REST path names it, and its id.
type Resource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Event is one event. Its fields are the closed ones of its kind; the data holds only what the kind lists.
type Event struct {
	ID       string         `json:"event_id"`
	Kind     string         `json:"kind"`
	At       time.Time      `json:"at"`
	KG       string         `json:"kg,omitempty"`
	Resource Resource       `json:"resource"`
	Data     map[string]any `json:"data"`

	seq uint64
}

// Place is the place in the log right after this event (what a reader that has seen it goes on from).
func (e Event) Place() Position { return Position{seq: e.seq} }

// The errors of the log; each has a kernel code the adapter turns into a problem.
var (
	// ErrIDMalformed is a text that is not an id of an event.
	ErrIDMalformed = errors.New("events: not an event id")
	// ErrTooOld is an id that no event of the log answers to any more: pruned by the retention, or of a server that started before this one.
	ErrTooOld = errors.New("events: the event id is older than the events kept")
	// ErrRestarted is an id the log gave before the server was restarted: the events are in the memory of a server and a restart loses them, so
	// the events between that id and now are not known. It is an ErrTooOld (the reader reads the state again), told apart so that the answer can
	// say why (ADR-0212).
	ErrRestarted = fmt.Errorf("%w: the server was restarted since the id was given, and the events of before are gone", ErrTooOld)
)

// Config is what a log is made of.
type Config struct {
	Clock kernel.Clock
	// Bytes gives the random key the ids are made with; the ids of one log are not read by another.
	Bytes kernel.ByteSource
	// Key is the key the ids are made with, kept across the restarts of a server (16 bytes), and Epoch the number of this start of the server,
	// which every id carries (ADR-0212). With a Key the ids of an earlier start are read as such (ErrRestarted) and not as the ids of another
	// log; without one the key is made from Bytes at each start and the ids of an earlier start are only too old.
	Key   []byte
	Epoch uint32
	// MaxEvents and MaxAge are how many events and for how long the log keeps them; zero is the default.
	MaxEvents int
	MaxAge    time.Duration
}

type entry struct {
	seq uint64
	ev  Event // without the id, which is made when a reader takes it
}

// Log keeps the events for a time, in the order they were committed in. It is safe for concurrent use.
type Log struct {
	clock     kernel.Clock
	block     cipher.Block
	epoch     uint32
	maxEvents int
	maxAge    time.Duration

	mu      sync.Mutex
	entries []entry
	next    uint64
	changed chan struct{}
}

// NewLog makes an empty log.
func NewLog(cfg Config) (*Log, error) {
	if cfg.Clock == nil || cfg.Bytes == nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "a log of events needs a clock and a source of random bytes")
	}
	key := cfg.Key
	if key == nil {
		key = make([]byte, 16)
		cfg.Bytes.Fill(key)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "the key of the ids of events")
	}
	l := &Log{clock: cfg.Clock, block: block, epoch: cfg.Epoch, maxEvents: cfg.MaxEvents, maxAge: cfg.MaxAge, next: 1, changed: make(chan struct{})}
	if l.maxEvents <= 0 {
		l.maxEvents = DefaultMaxEvents
	}
	if l.maxAge <= 0 {
		l.maxAge = DefaultMaxAge
	}
	return l, nil
}

// Limits gives how many events the log keeps and for how long (what GET /v1/capabilities tells).
func (l *Log) Limits() (maxEvents int, maxAge time.Duration) { return l.maxEvents, l.maxAge }

// Append puts an event of the kind into the log, at the end: the order of the calls (one lock) is the order readers see, so an event is
// never seen after one that was appended later. A field the kind does not list, a value that does not fit its type, or a missing field the
// kind does not mark optional is refused and nothing is kept (REQ-535). It gives the event with its id.
func (l *Log) Append(kind string, res Resource, kg string, data map[string]any) (Event, error) {
	k, ok := KindOf(kind)
	if !ok {
		return Event{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a kind of event", kind)
	}
	if err := check(k, data); err != nil {
		return Event{}, err
	}
	if res.Type != k.Resource || !idForm.MatchString(res.ID) || (kg != "" && !idForm.MatchString(kg)) {
		return Event{}, kernel.Errorf(kernel.CodeInvalidValue, "the event %s points at a resource of type %s with an id", kind, k.Resource)
	}
	own := make(map[string]any, len(data))
	for name, v := range data {
		own[name] = v
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now().UTC()
	e := entry{seq: l.next, ev: Event{Kind: kind, At: now, KG: kg, Resource: res, Data: own}}
	l.next++
	l.entries = append(l.entries, e)
	l.prune(now)
	close(l.changed)
	l.changed = make(chan struct{})
	return l.withID(e), nil
}

// check holds the fields of an event to the list of its kind.
func check(k Kind, data map[string]any) error {
	listed := map[string]Field{}
	for _, f := range k.Fields {
		listed[f.Name] = f
	}
	for name, v := range data {
		f, ok := listed[name]
		if !ok {
			return kernel.Errorf(kernel.CodeInvalidValue, "the event %s has no field %q: an event carries the fields of its list and nothing else", k.Code, name)
		}
		if !f.Valid(v) {
			return kernel.Errorf(kernel.CodeInvalidValue, "the field %q of the event %s does not fit its type %s", name, k.Code, f.Type)
		}
	}
	for _, f := range k.Fields {
		if _, has := data[f.Name]; !has && !f.Optional {
			return kernel.Errorf(kernel.CodeInvalidValue, "the event %s needs the field %q", k.Code, f.Name)
		}
	}
	return nil
}

// prune lets go of the events past the count or the age, oldest first. The caller holds the lock.
func (l *Log) prune(now time.Time) {
	drop := 0
	for drop < len(l.entries) && (len(l.entries)-drop > l.maxEvents || now.Sub(l.entries[drop].ev.At) > l.maxAge) {
		drop++
	}
	if drop > 0 {
		l.entries = append([]entry(nil), l.entries[drop:]...)
	}
}

// Changed gives a channel that is closed when an event is appended after this call.
func (l *Log) Changed() <-chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.changed
}

// Position is a place in the log: the id of the event it is after. The zero Position is before every event.
type Position struct{ seq uint64 }

// Start is the place before the oldest event the log keeps.
func (l *Log) Start() Position { return Position{} }

// End is the place after the newest event so far: a reader that goes on from it gets the events appended from now on.
func (l *Log) End() Position {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Position{seq: l.next - 1}
}

// After is the place of an id the log gave: a reader that goes on from it gets the events after that event. An id that is not one is
// ErrIDMalformed; one the log cannot go on from, because the events after it are not all kept (or it is of another log), is ErrTooOld.
func (l *Log) After(id string) (Position, error) {
	raw, ok := strings.CutPrefix(id, idPrefix)
	if !ok || len(raw) != 32 {
		return Position{}, ErrIDMalformed
	}
	b, err := hex.DecodeString(raw)
	if err != nil {
		return Position{}, ErrIDMalformed
	}
	l.block.Decrypt(b, b)
	if string(b[:4]) != magic {
		return Position{}, ErrTooOld // an id this log did not make: of a server that has gone with another key, or not one at all
	}
	if binary.BigEndian.Uint32(b[4:8]) != l.epoch {
		return Position{}, ErrRestarted // an id of an earlier start of this server: its events are gone
	}
	seq := binary.BigEndian.Uint64(b[8:])
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(l.clock.Now().UTC())
	oldest := l.next
	if len(l.entries) > 0 {
		oldest = l.entries[0].seq
	}
	if seq >= l.next {
		return Position{}, ErrIDMalformed
	}
	if seq+1 < oldest {
		return Position{}, ErrTooOld
	}
	return Position{seq: seq}, nil
}

// ID is the id of the event at the place, or "" for the place before every event.
func (l *Log) ID(p Position) string {
	if p.seq == 0 {
		return ""
	}
	return l.idOf(p.seq)
}

// Read gives up to limit events after the place, with the place of the last one it gave (the same place when it gave none). A place
// whose following events were pruned is ErrTooOld.
func (l *Log) Read(p Position, limit int) ([]Event, Position, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(l.clock.Now().UTC())
	if len(l.entries) > 0 && p.seq+1 < l.entries[0].seq {
		return nil, p, ErrTooOld
	}
	var out []Event
	for _, e := range l.entries {
		if e.seq <= p.seq {
			continue
		}
		if len(out) >= limit {
			break
		}
		out = append(out, l.withID(e))
		p = Position{seq: e.seq}
	}
	return out, p, nil
}

const (
	idPrefix = "ev_"
	magic    = "PXEV"
)

// withID makes the event with its id. The caller holds the lock or has the entry by itself.
func (l *Log) withID(e entry) Event {
	ev := e.ev
	ev.ID, ev.seq = l.idOf(e.seq), e.seq
	return ev
}

// idOf is the opaque id of the place seq: the number sealed with the key of the log, so that the ids of two events say nothing of how many
// events lie between them (a reader that sees only some events cannot count the others, REQ-537) and an id of another log is no id here.
func (l *Log) idOf(seq uint64) string {
	b := make([]byte, 16)
	copy(b, magic)
	binary.BigEndian.PutUint32(b[4:], l.epoch)
	binary.BigEndian.PutUint64(b[8:], seq)
	l.block.Encrypt(b, b)
	return idPrefix + hex.EncodeToString(b)
}

// Wait blocks until an event is appended after changed was taken from Changed, or the context ends.
func Wait(ctx context.Context, changed <-chan struct{}) error {
	select {
	case <-changed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
