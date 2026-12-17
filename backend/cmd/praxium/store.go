package main

import (
	"context"
	"flag"
	"log/slog"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/memstore"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The stores `api serve` can use (-store).
const (
	storeMemory   = "memory"
	storePostgres = "postgres"
	storeFile     = "file"
)

// openStore makes the store the server reads. The memory store is the default and lives as long as the process.
// The PostgreSQL store takes its DSN from a file, never from an argument or the environment, so the secret is in
// no process list and no log; the DSN is not part of any message here. The file store keeps the KG in a data folder
// (-store-data-dir) by an append-only log and snapshots (ADR-0034). The returned function closes the store; for the
// file store that takes the last snapshot, so its error matters.
func openStore(ctx context.Context, o serveOptions, d wiring) (graph.Store, func() error, error) {
	return openStoreLogged(ctx, o, d, slog.New(slog.DiscardHandler))
}

// openStoreLogged is openStore with a log for what the recovery of a file store did. A PostgreSQL store holds the store's own model
// (d.pgModels, or the standard one) and is brought up to it at once: the command line opens it so (ingest run).
func openStoreLogged(ctx context.Context, o serveOptions, d wiring, log *slog.Logger) (graph.Store, func() error, error) {
	st, closeStore, err := openStoreWith(ctx, o, d, log, d.pgModels)
	if err != nil || o.store != storePostgres {
		return st, closeStore, err
	}
	adjustSchemas(ctx, st, log)
	resumeWork(ctx, st, log)
	return st, closeStore, nil
}

// openStoreWith opens the store; a PostgreSQL store with the model provider given (nil: its own), and nothing done to its KGs: a server
// gives the provider of the definitions it holds and follows them before it does the rest of its start (ADR-0152).
func openStoreWith(ctx context.Context, o serveOptions, d wiring, log *slog.Logger, models pgstore.ModelProvider) (graph.Store, func() error, error) {
	if err := checkDataDir(o); err != nil {
		return nil, nil, err
	}
	if o.storeReadDSNFile != "" && o.store != storePostgres {
		return nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "-store-read-dsn-file belongs to -store postgres")
	}
	switch o.store {
	case storeMemory:
		if o.storeDSNFile != "" {
			return nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "-store-dsn-file belongs to -store postgres")
		}
		return memstore.New(), func() error { return nil }, nil
	case storePostgres:
		warnDBTLS(o, d, log)
		return openPostgresWith(ctx, o, d, models)
	case storeFile:
		return openFile(o, log)
	}
	return nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "unknown -store %q: use memory, postgres or file", o.store)
}

// checkDataDir checks -store-data-dir for the store (ADR-0133). With -store file it is the folder that keeps the KG, which
// openFile makes and locks. With -store postgres it is the folder of the definitions and the secrets, which the server
// reads, marks as served (servingmark.go) and does not make, so it has to be there: praxium ingest import, secret put and model apply make it
// before the server starts, and no command writes the definitions in it while the server runs (ADR-0252). The memory store has no folder.
func checkDataDir(o serveOptions) error {
	switch {
	case o.storeDataDir == "" || o.store == storeFile:
		return nil
	case o.store != storePostgres:
		return kernel.Errorf(kernel.CodeInvalidValue, "-store-data-dir belongs to -store file (the folder of the KG) or -store postgres (the folder of the definitions and secrets the server reads)")
	}
	if err := requireFolder(o.storeDataDir); err != nil {
		return kernel.Errorf(kernel.CodeNotFound, "-store-data-dir %s is not a folder: with -store postgres the server only reads the data folder of the definitions and secrets "+
			"and does not make it; praxium ingest import, praxium secret put or praxium model apply makes it", o.storeDataDir)
	}
	return nil
}

// openFile opens the built-in file store: the in-memory store with the file journal of the data folder under it.
// Only one process can have a folder open; a second one is refused.
func openFile(o serveOptions, log *slog.Logger) (graph.Store, func() error, error) {
	if o.storeDSNFile != "" {
		return nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "-store-dsn-file belongs to -store postgres")
	}
	if o.storeDataDir == "" {
		return nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "-store file needs -store-data-dir: the folder that holds the data")
	}
	disk, err := openDataDir(o.storeDataDir)
	if err != nil {
		return nil, nil, err
	}
	j, err := filejournal.Open(disk)
	if err != nil {
		return nil, nil, lockHint(err)
	}
	st, err := memstore.Open(j, memstore.Options{})
	if err != nil {
		return nil, nil, err
	}
	logRecovery(log, j.Report())
	return st, st.Close, nil
}

// logRecovery says what the recovery of the data folder did. A dropped tail and a fall back to an older snapshot
// are warnings: the first is a last record nobody was told had worked (or one damaged on disk), the second means
// the newest snapshot was damaged.
func logRecovery(log *slog.Logger, rep filejournal.Report) {
	log.Info("praxium file store recovered", slog.Uint64("snapshot", rep.SnapshotSeq),
		slog.Int64("replayed", int64(rep.Replayed)), slog.Uint64("last_record", rep.LastRecord))
	if rep.DroppedTail {
		log.Warn("praxium file store dropped the last record: it was cut and no answer had been returned for it",
			slog.Int64("dropped_bytes", rep.DroppedBytes))
	}
	if len(rep.SkippedSnapshots) > 0 {
		log.Warn("praxium file store recovered from an older snapshot: the newer one is damaged",
			slog.String("skipped", strings.Join(rep.SkippedSnapshots, ",")))
	}
}

// openPostgres opens the PostgreSQL store with its own model provider (d.pgModels, or the standard one).
func openPostgres(ctx context.Context, o serveOptions, d wiring) (graph.Store, func() error, error) {
	return openPostgresWith(ctx, o, d, d.pgModels)
}

// openPostgresWith opens the PostgreSQL store with the model provider given (nil: the standard one).
func openPostgresWith(ctx context.Context, o serveOptions, d wiring, models pgstore.ModelProvider) (graph.Store, func() error, error) {
	if o.storeDSNFile == "" {
		return nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "-store postgres needs -store-dsn-file: the file that holds the connection string")
	}
	dsn, readDSN, err := o.pgLink().dsns(d)
	if err != nil {
		return nil, nil, err
	}
	size := d.pools.sizeFor(partStore, flagSize(o.storeWriteConns, o.storeReadConns, o.storeQueryConns))
	cfg := pgstore.Config{DSN: dsn, ReadDSN: readDSN, MaxOpenConns: size.write, ReadConns: size.read,
		QueryConns: size.query, AuditConns: size.audit, NewConnsPerSecond: o.storeNewConns, Dialer: o.storeTCP.dialer(), Models: models}
	st, err := pgstore.Open(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	d.pools.opened(partStore, size)
	return st, st.Close, nil
}

// schemaAdjuster is a store that can bring the storage schemas of KGs made by an older build up to this one (the
// PostgreSQL store).
type schemaAdjuster interface {
	AdjustOldSchemas(ctx context.Context) ([]pgstore.SchemaStartup, error)
}

// adjustSchemas brings the KGs that an older build made, or that were made from another model, up to this build and the
// model the server holds before the server answers (ADR-0095, ADR-0149), so that a new generator of the schema plan or a
// model that adds to the one before does not close the KGs made before it. A KG it cannot adjust, because the difference is
// not an addition, because another server is adjusting it or because the KG writes with definitions ahead of this server,
// is a log line with the reason; one that failed is a warning, not a reason to stay down (the same rule as resumeWork).
// Such a KG stays refused, with the reason, until it is adjusted.
func adjustSchemas(ctx context.Context, st graph.Store, log *slog.Logger) {
	a, ok := st.(schemaAdjuster)
	if !ok {
		return
	}
	_, _ = adjustSchemasSaid(ctx, a, log)
}

// adjustSchemasSaid is adjustSchemas on a store that can adjust, which gives what it did: the following of a server's start uses it as
// its physical addition (ADR-0152).
func adjustSchemasSaid(ctx context.Context, a schemaAdjuster, log *slog.Logger) ([]pgstore.SchemaStartup, error) {
	sayRaises(ctx, a, log)
	done, err := a.AdjustOldSchemas(ctx)
	for _, d := range done {
		if d.Adjusted {
			log.Info("praxium brought the storage schema of a KG up to this build and the model it holds", slog.String("kg", d.KG.String()))
			continue
		}
		log.Info("praxium left the storage schema of a KG as it is", slog.String("kg", d.KG.String()),
			slog.String("reason", d.Reason))
	}
	if err != nil {
		log.Warn("praxium could not bring the storage schema of a KG up to this build", slog.String("error", err.Error()))
	}
	return done, err
}

// raiseTeller is a store that can list the KGs whose storage schema the start is about to bring up from an older generator.
type raiseTeller interface {
	GeneratorsBehind(ctx context.Context) ([]pgstore.GeneratorRaise, error)
}

// sayRaises says, before the adjustment, each KG whose storage schema it is about to bring up from an older generator: a release of that
// generator cannot open the KG after it, and the way back to one is the backup made before (ADR-0142 decision 21, ADR-0164).
func sayRaises(ctx context.Context, a schemaAdjuster, log *slog.Logger) {
	t, ok := a.(raiseTeller)
	if !ok {
		return
	}
	raises, err := t.GeneratorsBehind(ctx)
	if err != nil {
		log.Warn("praxium could not list the KGs whose storage schema an older build made", slog.String("error", err.Error()))
	}
	for _, r := range raises {
		log.Warn("praxium is about to bring the storage schema of a KG up to the generator of this build; after this a build of the older "+
			"generator cannot open the KG, and the way back to it is the backup made before", slog.String("kg", r.KG.String()),
			slog.Int("from_generator", r.From), slog.Int("to_generator", r.To))
	}
}

// workResumer is a store that can end the abandon or restore a server left half done (the PostgreSQL store).
type workResumer interface {
	ResumeAllWork(ctx context.Context) ([]graph.KGID, error)
}

// resumeWork ends the abandon or restore that a KG's head says a server left half done (ADR-0094): the KGs are
// whole before the server answers. A KG whose work cannot be ended is a warning, not a reason to stay down; it stays
// closed or refusing writes as its head says, and the next lease of it tries again.
func resumeWork(ctx context.Context, st graph.Store, log *slog.Logger) {
	r, ok := st.(workResumer)
	if !ok {
		return
	}
	resumed, err := r.ResumeAllWork(ctx)
	for _, kg := range resumed {
		log.Info("praxium ended the work a server left half done on a KG", slog.String("kg", kg.String()))
	}
	if err != nil {
		log.Warn("praxium could not end the work half done on a KG", slog.String("error", err.Error()))
	}
}

// lockHint says what to do about a data folder another process has open: stop that process. The folder holds one
// writer at a time (ADR-0034).
func lockHint(err error) error {
	if kernel.CodeOf(err) != filejournal.CodeLocked {
		return err
	}
	return kernel.Wrap(filejournal.CodeLocked, err, "another praxium has this data folder open (a server such as praxium local, or another ingest run); stop it and run this again")
}

// addPoolFlags adds the flags of the PostgreSQL pools to a command that opens the PostgreSQL store (ADR-0084).
func addPoolFlags(fs *flag.FlagSet, o *serveOptions) {
	fs.StringVar(&o.storeReadDSNFile, "store-read-dsn-file", "", "-store postgres: the file that holds the connection string of the read pool (default: the one of -store-dsn-file)")
	fs.IntVar(&o.storeWriteConns, "store-write-conns", 0, "-store postgres: the most connections of the write pool (default 8)")
	fs.IntVar(&o.storeReadConns, "store-read-conns", 0, "-store postgres: the most connections of the read pool (default 8)")
	fs.IntVar(&o.storeQueryConns, "store-query-conns", 0, "-store postgres: the most connections of the pool of free-form queries (default 4)")
	fs.IntVar(&o.storeNewConns, "store-new-conns-per-second", 0, "-store postgres: the most new connections all the pools open in a second (default 20)")
	fs.DurationVar(&o.storeTCP.keepIdle, "store-tcp-keepalive-idle", 0, "-store postgres: how long a connection is idle before TCP keepalive probes it (default 10s; negative: no keepalive)")
	fs.DurationVar(&o.storeTCP.keepInterval, "store-tcp-keepalive-interval", 0, "-store postgres: the time between keepalive probes (default 5s)")
	fs.IntVar(&o.storeTCP.keepCount, "store-tcp-keepalive-count", 0, "-store postgres: the probes that go unanswered before the connection is closed (default 3)")
	fs.DurationVar(&o.storeTCP.userTimeout, "store-tcp-user-timeout", 0, "-store postgres: how long sent data may go unacknowledged before the connection is closed, TCP_USER_TIMEOUT (default 30s; "+
		"negative: off; Linux only)")
}
