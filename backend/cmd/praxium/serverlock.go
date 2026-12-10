package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The closed beta supports one server on a database (ADR-0212). A server on a PostgreSQL store takes a lock of the database at its start and
// keeps it until it ends: a second server is refused with the reason and the way out, and a server that finds the lock in the hands of another
// after a cut of its connection stops. The file store has the lock of its folder, and the memory store has no one to share with.

// serverLocker is a store that can take the lock of the server (the PostgreSQL store).
type serverLocker interface {
	TakeServerLock(ctx context.Context, opts pgconn.ServerLockOptions) (*pgconn.ServerLock, error)
}

// openHeldStore opens the store and takes the lock of the server on it. It makes the count of the sets of pools the server opens when there is none
// (d.pools), gives the context the server runs under (it ends when the server loses the lock to another), a function that takes the error the server
// ends with and gives the reason it lost the lock instead when it did, and the function that lets the lock go and closes the store.
func openHeldStore(ctx context.Context, o serveOptions, d *wiring, log *slog.Logger, models pgstore.ModelProvider) (context.Context, graph.Store, func(error) error, func() error, error) {
	plan, err := planConnections(o)
	if err != nil {
		return ctx, nil, nil, nil, err
	}
	if d.pools == nil {
		d.pools = &poolCount{}
	}
	d.pools.plan = plan
	store, closeStore, err := openStoreWith(ctx, o, *d, log, models)
	if err != nil {
		return ctx, nil, nil, nil, err
	}
	ctx, lost, release, err := holdServerLock(ctx, store, *d, log)
	if err != nil {
		_ = closeStore()
		return ctx, nil, nil, nil, err
	}
	endedBy := func(err error) error {
		if cause := lost(); cause != nil {
			return cause
		}
		return err
	}
	return ctx, store, endedBy, func() error { release(); return closeStore() }, nil
}

// holdServerLock takes the lock of the server when the store is one that has it. It gives the context the server runs under (it ends when the
// server loses the lock to another), the function that says why it ended for that reason (nil when it did not), and the function that lets the
// lock go. For any other store it gives the context as it is and functions that do nothing.
func holdServerLock(ctx context.Context, store graph.Store, d wiring, log *slog.Logger) (context.Context, func() error, func(), error) {
	locker, ok := store.(serverLocker)
	if !ok {
		return ctx, func() error { return nil }, func() {}, nil
	}
	opts := d.serverLock
	opts.Notice = func(what string, err error) { noticeServerLock(log, what, err) }
	lock, err := locker.TakeServerLock(ctx, opts)
	if errors.Is(err, pgconn.ErrServerLockHeld) {
		log.Error("praxium cannot start: another server is running on this database",
			slog.String("reason", err.Error()),
			slog.String("fix", "stop the other server, or run one replica only (the closed beta supports one server); a new server that starts while the old one is going down waits for it for up to a minute"))
	}
	if err != nil {
		return ctx, nil, nil, err
	}
	log.Info("praxium holds the lock of the server on this database")
	ctx, stop := context.WithCancel(ctx)
	var once sync.Once
	release := func() {
		once.Do(func() {
			stop()
			lock.Release()
		})
	}
	go func() {
		select {
		case <-lock.Lost():
			stop()
		case <-ctx.Done():
		}
	}()
	return ctx, lock.Err, release, nil
}

// noticeServerLock says what happened to the lock of the server.
func noticeServerLock(log *slog.Logger, what string, err error) {
	switch what {
	case "lost":
		log.Warn("praxium lost the connection that holds the lock of the server and tries to take the lock again", slog.String("error", err.Error()))
	case "retaken":
		log.Info("praxium took the lock of the server again")
	default:
		log.Error("praxium stops: another server took the lock of this database while this one had lost its connection (the closed beta supports one server)",
			slog.String("error", err.Error()))
	}
}
