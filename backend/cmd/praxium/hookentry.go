package main

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/hookin"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
	"github.com/ysk6506/praxium/backend/internal/secretsfile"
)

// The entrance of the receiving webhooks of a server (ADR-0107, ADR-0256): POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive, which the package
// hookin answers. This file puts it together from what the server has: the webhooks the definitions of the sources declare (kept in memory, as the entrance
// asks before it has proven anyone), the keys that `praxium secret webhook-*` and the routes under /v1/sources/{id}/webhook-keys make (read from the file of
// the webhook keys each time, so a key issued or retired by either is the one the entrance checks at the next call), and the service of the runs that takes
// what a webhook of the kind records brings. Like the keys, it holds no lock of the data folder: it only reads.

// hookBookEvery is how old the webhooks in memory may be before the next call asks for them again, and hookBookTimeout how long that asking may take.
const (
	hookBookEvery   = 5 * time.Second
	hookBookTimeout = 20 * time.Second
)

// hookBook is the hookin.Directory: the webhooks of the sources of the head of the definitions, and whether each source takes calls. Hook never reads a store: a
// call that finds the list old starts one reading in the background (one at a time) and is answered from the list it has.
type hookBook struct {
	items *itemsDesk
	held  func(string) bool
	clock kernel.Clock
	log   *slog.Logger

	mu      sync.RWMutex
	hooks   map[string]hookin.Hook
	open    map[string]bool
	loaded  time.Time
	loading atomic.Bool
}

var _ hookin.Directory = (*hookBook)(nil)

func newHookBook(items *itemsDesk, held func(string) bool, clock kernel.Clock, log *slog.Logger) *hookBook {
	b := &hookBook{items: items, held: held, clock: clock, log: log, hooks: map[string]hookin.Hook{}, open: map[string]bool{}}
	ctx, cancel := context.WithTimeout(context.Background(), hookBookTimeout)
	defer cancel()
	b.refresh(ctx)
	return b
}

// refresh reads the sources of the head and replaces the list. A head that cannot be read leaves the list as it was.
func (b *hookBook) refresh(ctx context.Context) {
	_, items, err := b.items.head(ctx)
	if err != nil {
		b.log.Warn("the webhooks of the sources could not be read for the entrance of the webhooks", slog.String("error", string(kernel.CodeOf(err))))
		return
	}
	hooks, open := map[string]hookin.Hook{}, map[string]bool{}
	for _, it := range items {
		if it.Kind != ingest.ItemKindSource {
			continue
		}
		src, err := ingest.ParseAdapterSource(bytes.NewReader(it.Body))
		if err != nil {
			continue
		}
		open[src.ID] = !src.Disabled
		for _, w := range src.Webhooks {
			if h, err := hookin.HookOf(w); err == nil {
				hooks[src.ID+"/"+w.ID] = h
			}
		}
	}
	b.mu.Lock()
	b.hooks, b.open, b.loaded = hooks, open, b.clock.Now()
	b.mu.Unlock()
}

// fresh starts a new reading when the list is old and none is going on.
func (b *hookBook) fresh() {
	b.mu.RLock()
	old := b.clock.Now().Sub(b.loaded) >= hookBookEvery
	b.mu.RUnlock()
	if !old || !b.loading.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer b.loading.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), hookBookTimeout)
		defer cancel()
		b.refresh(ctx)
	}()
}

// Hook implements hookin.Directory.
func (b *hookBook) Hook(source, webhook string) (hookin.Hook, bool) {
	b.fresh()
	b.mu.RLock()
	defer b.mu.RUnlock()
	h, ok := b.hooks[source+"/"+webhook]
	return h, ok
}

// Receiving implements hookin.Directory: the source is defined, not stopped in its definition and not on hold.
func (b *hookBook) Receiving(_ context.Context, source string) (bool, error) {
	b.mu.RLock()
	open := b.open[source]
	b.mu.RUnlock()
	return open && (b.held == nil || !b.held(source)), nil
}

// liveHookStore is the secrets.Store of the webhooks as the entrance needs it: the file of the webhooks read anew for each call, and nothing written. The
// files are replaced whole (a temporary file renamed over the old), so a read sees the state before a change or the state after it.
type liveHookStore struct{ dir string }

var _ secrets.Store = liveHookStore{}

func (s liveHookStore) open() (*secretsfile.Store, secretDisk, error) {
	disk, err := openSecretDisk(s.dir, true)
	if err != nil {
		return nil, disk, err
	}
	st, err := secretsfile.OpenWebhooks(disk)
	return st, disk, err
}

func (s liveHookStore) Get(ctx context.Context, id string) (secrets.Record, bool, error) {
	st, _, err := s.open()
	if err != nil {
		return secrets.Record{}, false, err
	}
	return st.Get(ctx, id)
}

func (s liveHookStore) List(ctx context.Context) ([]secrets.Record, error) {
	st, _, err := s.open()
	if err != nil {
		return nil, err
	}
	return st.List(ctx)
}

func (liveHookStore) Put(context.Context, secrets.Record) error {
	return kernel.Errorf(kernel.CodeInternal, "the entrance of the webhooks only reads the keys")
}

func (liveHookStore) Delete(context.Context, string) (bool, error) {
	return false, kernel.Errorf(kernel.CodeInternal, "the entrance of the webhooks only reads the keys")
}

// liveHookKeys is the secrets.KeyProvider of the entrance: the webhook key file found as the commands find it, asked for only when a key has to be opened.
type liveHookKeys struct {
	w   wiring
	loc secretLocation
}

func (k liveHookKeys) MasterKey() (*secrets.MasterKey, error) {
	store := liveHookStore{dir: k.loc.dataDir}
	st, disk, err := store.open()
	if err != nil {
		return nil, err
	}
	keys := &fileHookKeys{fileKeys: newFileKeys(k.w, k.loc, disk, &secretStore{store: st, bytes: productBytes()}, false), store: st}
	return keys.MasterKey()
}

// newHookVerifier is the check of the proof of a call: the service of the secrets with the keys of the webhooks, read as above.
func newHookVerifier(w wiring, loc secretLocation) (secrets.Verifier, error) {
	svc, err := secrets.New(secrets.Config{Store: secrets.NewMemoryStore(), WebhookStore: liveHookStore{dir: loc.dataDir}, Keys: secrets.NoKey(),
		WebhookKeys: liveHookKeys{w: w, loc: loc}, Clock: w.clock, Bytes: productBytes()})
	if err != nil {
		return nil, err
	}
	return svc.Verifier(), nil
}

// mountWebhooks gives the server the entrance of the receiving webhooks, for a server that reads sources and has the folder of their definitions.
func mountWebhooks(cfg *httpapi.Config, d wiring, on servedStore, runs *ingestsvc.Service, sources *sourceKit, trustProxy bool) error {
	desk, ok := cfg.DefinitionItems.(*itemsDesk)
	if !ok || runs == nil || sources == nil {
		return nil
	}
	verifier, err := newHookVerifier(d, sources.hookLoc)
	if err != nil {
		return err
	}
	entrance, err := hookin.New(hookin.Config{
		Directory: newHookBook(desk, on.holdFunc(), d.clock, on.log), Sink: runs, Records: ingestsvc.WebhookRecords{Service: runs},
		Verifier: verifier, Clock: d.clock, Logger: on.log, TrustProxy: trustProxy,
	})
	if err != nil {
		return err
	}
	cfg.Mounts = append(cfg.Mounts, httpapi.Mount{Match: hookin.Match, Handler: entrance})
	return nil
}

// wireIngest gives the config the service of the runs and, when the server holds a model folder, the routes of the definition items and
// the entrance of the webhooks received (ADR-0256). A server without the service gives it nothing: it must say so.
func wireIngest(cfg *httpapi.Config, p serverPlan, d wiring, on servedStore, runs *ingestsvc.Service, sources *sourceKit) error {
	if runs == nil { // never a typed nil in the interface
		return nil
	}
	cfg.Ingest = runs
	dir := modelFolder(p.opts)
	if dir == "" {
		return nil
	}
	wireItems(cfg, dir, d, on.follow, sources, on)
	return mountWebhooks(cfg, d, on, runs, sources, p.opts.behindProxy)
}
