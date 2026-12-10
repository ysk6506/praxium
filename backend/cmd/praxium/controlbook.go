package main

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// The two lists an operator keeps to stop things at once (ADR-0194 10): the sources that a leaked secret holds, and the queries that are turned off.
// They are records of the identity store (the kinds below), so that a restart does not let go of what was stopped and the file and PostgreSQL stores
// keep them with the users. No value of a secret is in them: the ids of sources and of queries and the reason an operator wrote.

const (
	kindHold        = "hold"
	kindQuerySwitch = "query_switch"
	// holdRefresh is how long a server trusts what it read of the holds: another server that put a source on hold is seen within it.
	holdRefresh = 5 * time.Second
	// switchRefresh is how often a server reads the switches of the queries again, so that a switch written to the store by anything but this
	// server's own route (a command line, a restore of the store) turns a query off or on without a restart (ADR-0212).
	switchRefresh = 5 * time.Second
	controlTry    = 8
)

// holdRec is the record of one secret: the sources it holds.
type holdRec struct {
	Sources    []string  `json:"sources"`
	Reason     string    `json:"reason"`
	HeldBy     string    `json:"held_by"`
	HeldAt     time.Time `json:"held_at"`
	ReleasedAt time.Time `json:"released_at,omitempty"`
	ReleasedBy string    `json:"released_by,omitempty"`
}

// holdBook implements httpapi.SourceHolds over the identity store, and tells the service of the runs whether a source is on hold.
type holdBook struct {
	store identity.Store
	clock kernel.Clock

	mu     sync.Mutex
	cache  map[string]bool
	loaded time.Time
}

var _ httpapi.SourceHolds = (*holdBook)(nil)

func newHoldBook(store identity.Store, clock kernel.Clock) *holdBook {
	return &holdBook{store: store, clock: clock}
}

func (h *holdBook) read(ctx context.Context, secretID string) (holdRec, int64, error) {
	data, ver, err := h.store.Get(ctx, kindHold, secretID)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return holdRec{}, 0, nil
		}
		return holdRec{}, 0, err
	}
	var rec holdRec
	if err := json.Unmarshal(data, &rec); err != nil {
		return holdRec{}, 0, kernel.Wrap(kernel.CodeInternal, err, "a hold record is not readable")
	}
	return rec, ver, nil
}

// Hold puts the sources on hold for the secret. A hold the secret has already grows by the sources that are new.
func (h *holdBook) Hold(ctx context.Context, by access.Subject, secretID string, sources []string, reason string) error {
	err := h.update(ctx, secretID, func(rec holdRec) holdRec {
		merged := slices.Clone(rec.Sources)
		if !rec.ReleasedAt.IsZero() {
			merged = nil
		}
		for _, s := range sources {
			if !slices.Contains(merged, s) {
				merged = append(merged, s)
			}
		}
		slices.Sort(merged)
		return holdRec{Sources: merged, Reason: reason, HeldBy: by.ID, HeldAt: h.clock.Now().UTC()}
	})
	if err == nil {
		h.forget()
	}
	return err
}

// Release lets go the sources the secret holds and says which they were.
func (h *holdBook) Release(ctx context.Context, by access.Subject, secretID string) ([]string, error) {
	var freed []string
	err := h.update(ctx, secretID, func(rec holdRec) holdRec {
		freed = slices.Clone(rec.Sources)
		if !rec.ReleasedAt.IsZero() {
			freed = nil
		}
		rec.Sources = nil
		rec.ReleasedAt, rec.ReleasedBy = h.clock.Now().UTC(), by.ID
		return rec
	})
	if err == nil {
		h.forget()
	}
	return freed, err
}

// HeldBy says which sources the secret holds now.
func (h *holdBook) HeldBy(ctx context.Context, secretID string) ([]string, error) {
	rec, _, err := h.read(ctx, secretID)
	if err != nil {
		return nil, err
	}
	return rec.Sources, nil
}

func (h *holdBook) update(ctx context.Context, secretID string, change func(holdRec) holdRec) error {
	for try := 0; try < controlTry; try++ {
		rec, ver, err := h.read(ctx, secretID)
		if err != nil {
			return err
		}
		data, err := json.Marshal(change(rec))
		if err != nil {
			return err
		}
		if _, err = h.store.Put(ctx, kindHold, secretID, data, ver); err == nil {
			return nil
		} else if kernel.CodeOf(err) != kernel.CodeConflict {
			return err
		}
	}
	return kernel.Errorf(kernel.CodeConflict, "the hold of %s kept changing", secretID)
}

func (h *holdBook) forget() {
	h.mu.Lock()
	h.loaded = time.Time{}
	h.mu.Unlock()
}

// Held says whether a source is on hold. It answers from what it read a few seconds ago, and a source it cannot tell about is not let through: an
// error of the store means held.
func (h *holdBook) Held(source string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cache == nil || h.clock.Now().Sub(h.loaded) >= holdRefresh || h.loaded.IsZero() {
		fresh := map[string]bool{}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := h.store.Scan(ctx, kindHold, func(_ string, data []byte, _ int64) error {
			var rec holdRec
			if json.Unmarshal(data, &rec) == nil {
				for _, s := range rec.Sources {
					fresh[s] = true
				}
			}
			return nil
		})
		if err != nil {
			return true
		}
		h.cache, h.loaded = fresh, h.clock.Now()
	}
	return h.cache[source]
}

// switchRec is the record of one switch.
type switchRec struct {
	Kind       string    `json:"kind"`
	Key        string    `json:"key"`
	Reason     string    `json:"reason"`
	By         string    `json:"by"`
	Since      time.Time `json:"since"`
	RestoredAt time.Time `json:"restored_at,omitempty"`
	RestoredBy string    `json:"restored_by,omitempty"`
}

// switchBook implements httpapi.QuerySwitches over the switches of the executor and the identity store.
type switchBook struct {
	sw    *queryexec.Switches
	store identity.Store
	clock kernel.Clock
	mu    sync.Mutex
	// applied is what the executor of this server is told is off now, by the id of the switch.
	applied map[string]switchRec
}

var _ httpapi.QuerySwitches = (*switchBook)(nil)

func switchID(kind, key string) string {
	if kind == httpapi.SwitchSavedQuery {
		return "saved_" + key
	}
	return kind + "_" + key
}

// newSwitchBook makes the book and turns off, in the executor, every query the store says is off: a restart does not turn a query on.
func newSwitchBook(ctx context.Context, sw *queryexec.Switches, store identity.Store, clock kernel.Clock) (*switchBook, error) {
	b := &switchBook{sw: sw, store: store, clock: clock, applied: map[string]switchRec{}}
	return b, b.Sync(ctx)
}

// Sync reads the switches of the store and brings the executor to them: a query the store says is off is turned off and one that is no longer off
// is turned on, whoever wrote the change. The turning off is the one that matters (a leaking query is stopped at once), and a read that fails
// leaves the executor as it is.
func (b *switchBook) Sync(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	want := map[string]switchRec{}
	err := b.store.Scan(ctx, kindQuerySwitch, func(_ string, data []byte, _ int64) error {
		var rec switchRec
		if json.Unmarshal(data, &rec) == nil && rec.RestoredAt.IsZero() {
			want[switchID(rec.Kind, rec.Key)] = rec
		}
		return nil
	})
	if err != nil {
		return err
	}
	for id, rec := range want {
		if _, on := b.applied[id]; !on {
			b.apply(rec, true)
			b.applied[id] = rec
		}
	}
	for id, rec := range b.applied {
		if _, still := want[id]; !still {
			b.apply(rec, false)
			delete(b.applied, id)
		}
	}
	return nil
}

// follow reads the switches again every period until the context ends; a read that fails is told to onErr and tried again at the next period.
func (b *switchBook) follow(ctx context.Context, every time.Duration, onErr func(error)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := b.Sync(ctx); err != nil && ctx.Err() == nil {
				onErr(err)
			}
		}
	}
}

func (b *switchBook) apply(rec switchRec, off bool) int {
	switch rec.Kind {
	case httpapi.SwitchSavedQuery:
		if off {
			return b.sw.KillSaved(rec.Key)
		}
		b.sw.RestoreSaved(rec.Key)
	case httpapi.SwitchStatement:
		if off {
			return b.sw.KillHash(rec.Key)
		}
		b.sw.RestoreHash(rec.Key)
	}
	return 0
}

func (b *switchBook) viewOf(rec switchRec) httpapi.QuerySwitch {
	return httpapi.QuerySwitch{ID: switchID(rec.Kind, rec.Key), Kind: rec.Kind, Key: rec.Key, Reason: rec.Reason, By: rec.By, Since: rec.Since}
}

func (b *switchBook) List(ctx context.Context) ([]httpapi.QuerySwitch, error) {
	var out []httpapi.QuerySwitch
	err := b.store.Scan(ctx, kindQuerySwitch, func(_ string, data []byte, _ int64) error {
		var rec switchRec
		if json.Unmarshal(data, &rec) == nil && rec.RestoredAt.IsZero() {
			out = append(out, b.viewOf(rec))
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, err
}

func (b *switchBook) Off(ctx context.Context, by access.Subject, kind, key, reason string) (httpapi.QuerySwitch, int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := switchID(kind, key)
	rec := switchRec{Kind: kind, Key: key, Reason: reason, By: by.ID, Since: b.clock.Now().UTC()}
	data, ver, err := b.store.Get(ctx, kindQuerySwitch, id)
	switch {
	case err == nil:
		var old switchRec
		if json.Unmarshal(data, &old) == nil && old.RestoredAt.IsZero() {
			return b.viewOf(old), 0, nil // already off: nothing more ends
		}
	case kernel.CodeOf(err) == kernel.CodeNotFound:
		ver = 0
	default:
		return httpapi.QuerySwitch{}, 0, err
	}
	out, err := json.Marshal(rec)
	if err != nil {
		return httpapi.QuerySwitch{}, 0, err
	}
	if _, err = b.store.Put(ctx, kindQuerySwitch, id, out, ver); err != nil {
		return httpapi.QuerySwitch{}, 0, err
	}
	b.applied[id] = rec
	return b.viewOf(rec), b.apply(rec, true), nil
}

func (b *switchBook) On(ctx context.Context, by access.Subject, id string) (httpapi.QuerySwitch, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ver, err := b.store.Get(ctx, kindQuerySwitch, id)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			return httpapi.QuerySwitch{}, &httpapi.QuerySwitchMissing{ID: id}
		}
		return httpapi.QuerySwitch{}, err
	}
	var rec switchRec
	if err := json.Unmarshal(data, &rec); err != nil {
		return httpapi.QuerySwitch{}, err
	}
	if !rec.RestoredAt.IsZero() {
		return httpapi.QuerySwitch{}, &httpapi.QuerySwitchMissing{ID: id}
	}
	view := b.viewOf(rec)
	rec.RestoredAt, rec.RestoredBy = b.clock.Now().UTC(), by.ID
	out, err := json.Marshal(rec)
	if err != nil {
		return httpapi.QuerySwitch{}, err
	}
	if _, err = b.store.Put(ctx, kindQuerySwitch, id, out, ver); err != nil {
		return httpapi.QuerySwitch{}, err
	}
	b.apply(rec, false)
	delete(b.applied, id)
	return view, nil
}
