package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// failingScan is a store whose scan can be made to fail.
type failingScan struct {
	identity.Store
	fail bool
}

func (f *failingScan) Scan(ctx context.Context, kind string, fn func(id string, data []byte, ver int64) error) error {
	if f.fail {
		return errors.New("the store cannot be read")
	}
	return f.Store.Scan(ctx, kind, fn)
}

// [REQ-1193]
// A switch written to the store by something other than this server's own route (a command line, another process) is applied to the executor at the
// next read, in both directions, without a restart; a read that fails leaves the executor as it is.
func TestASwitchWrittenToTheStoreIsAppliedWithoutARestart(t *testing.T) {
	ctx := context.Background()
	mem := identity.NewMemoryStore()
	store := &failingScan{Store: mem}
	sw := queryexec.NewSwitches()
	clock := kernel.NewManualClock(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC))
	book, err := newSwitchBook(ctx, sw, store, clock)
	if err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("0f", 32)
	put := func(rec switchRec) {
		t.Helper()
		data, _ := json.Marshal(rec)
		_, ver, err := mem.Get(ctx, kindQuerySwitch, switchID(rec.Kind, rec.Key))
		if kernel.CodeOf(err) == kernel.CodeNotFound {
			ver = 0
		} else if err != nil {
			t.Fatal(err)
		}
		if _, err := mem.Put(ctx, kindQuerySwitch, switchID(rec.Kind, rec.Key), data, ver); err != nil {
			t.Fatal(err)
		}
	}
	off := switchRec{Kind: httpapi.SwitchSavedQuery, Key: "q9", Reason: "leaks", By: "ops", Since: clock.Now()}
	put(off)
	put(switchRec{Kind: httpapi.SwitchStatement, Key: hash, Reason: "slow", By: "ops", Since: clock.Now()})
	if sw.Killed("q9", "") {
		t.Fatal("nothing told the executor yet")
	}
	if err := book.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	if !sw.Killed("q9", "") || !sw.Killed("", hash) {
		t.Fatal("a switch another writer made is not applied")
	}

	// the store cannot be read: what is off stays off
	store.fail = true
	if err := book.Sync(ctx); err == nil || !sw.Killed("q9", "") {
		t.Fatalf("a failed read changed the executor: %v", err)
	}
	store.fail = false

	// turned on by another writer
	off.RestoredAt, off.RestoredBy = clock.Now(), "ops"
	put(off)
	if err := book.Sync(ctx); err != nil || sw.Killed("q9", "") || !sw.Killed("", hash) {
		t.Fatalf("the restore is not applied: %v", err)
	}

	// the loop that does it every period
	put(switchRec{Kind: httpapi.SwitchSavedQuery, Key: "q10", Reason: "slow", By: "ops", Since: clock.Now()})
	loop, stop := context.WithCancel(ctx)
	defer stop()
	go book.follow(loop, 10*time.Millisecond, func(error) {})
	for end := time.Now().Add(10 * time.Second); !sw.Killed("q10", "") && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
	}
	if !sw.Killed("q10", "") {
		t.Fatal("the loop did not apply the switch")
	}
	if switchRefresh > 5*time.Second {
		t.Errorf("the switches are read every %v, not within five seconds", switchRefresh)
	}
}
