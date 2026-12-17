package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// `praxium ingest rekey` (ADR-0244): moves a KG that is hashed with the fixed key of the first generation to the key of the installation, so that the
// hashes of its confidential values cannot be used to check a guess. No value changes and no change is told: the rows that hold a confidential value
// are written again with the same attributes and a new content hash, the old rows going to the history.

const ingestRekeyUsage = "usage: praxium ingest rekey -store-dsn-file <file> [-kg main] [-data-dir <folder>] [-hash-key-file <file>]"

const ingestRekeyBody = `Moves a KG to the hash key of the installation. A KG that was made by a version before this one hashes its confidential values
with a fixed key that anyone who has the program can use to check a guess of a value, from the hashes alone. The hash key of the
installation is a file that only the installation holds (-hash-key-file, by default <your configuration folder>/praxium/keys/<token of
the installation>.hash.key, made the first time it is needed). A KG that is new is made with it; a KG that is there keeps the fixed key, which
changes no hash on an upgrade, until this command moves it.

The command checks that the stored hash of every row that holds a confidential value is the one the fixed key gives, writes those rows again
with the new hash (one change number for each chunk, with no entry in the list of changes, so no value is seen to change and no program that
follows the KG is told of one), and seals a version. It stops, and moves nothing further, at a row whose hash is neither the old nor the new one.
Run again after a stop or a cut-off: the rows that are moved are left, and the command goes on with the rest (the readers of the KG see the moved rows only when the last is written).

Keep a copy of the key file somewhere safe: a KG of the new generation cannot be read into, or checked, without it, and a new key would hash every
confidential value anew. Stop the runs of the KG first: the command refuses while one is going on.
Exit codes: 0 moved, or nothing to move; 1 refused or failed; 2 the command line is wrong.
`

type rekeyFlags struct {
	dsnFile, kg, dataDir, hashKeyFile string
}

func newIngestRekeyFlags(f *rekeyFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("ingest rekey", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dsnFile, "store-dsn-file", "", "the file with the connection string of the PostgreSQL database the KG is in (required)")
	fs.StringVar(&f.kg, "kg", "main", "the KG to move, by id or name")
	fs.StringVar(&f.dataDir, "data-dir", "", "the data folder of the definitions, when the KG has organization properties (default: the standard model)")
	fs.StringVar(&f.hashKeyFile, "hash-key-file", "", "the hash key file of the installation (default: <your configuration folder>/praxium/keys/<token of the installation>.hash.key)")
	return fs
}

func rekeyHelpEntry(out map[string]helpEntry) {
	out["ingest rekey"] = helpEntry{usage: ingestRekeyUsage, body: ingestRekeyBody, flags: func() *flag.FlagSet { return newIngestRekeyFlags(&rekeyFlags{}) }}
}

func runIngestRekey(args []string, stdout, stderr io.Writer, w wiring) int {
	var f rekeyFlags
	fs := newIngestRekeyFlags(&f)
	if err := fs.Parse(args); err != nil {
		return usageFail(stderr, flagProblem(err), "ingest rekey")
	}
	if fs.NArg() > 0 {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "unexpected argument %q", fs.Arg(0)), "ingest rekey")
	}
	if f.dsnFile == "" {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "ingest rekey needs -store-dsn-file <file>: the file with the connection string of the PostgreSQL database the KG is in"), "ingest rekey")
	}
	if err := ingestRekey(f, stdout, w); err != nil {
		printFailure(stderr, err)
		return exitFailure
	}
	return exitOK
}

// rekeyRig is what the command works on: the store of the KGs and the record of runs, opened as `ingest run` opens them, with the model followed.
type rekeyRig struct {
	store graph.Store
	runs  *pgingest.Store
	h     *holder
	close func()
}

// openRekey opens the stores and follows the definitions of -data-dir for the model, as the first thing `ingest run` does.
func openRekey(ctx context.Context, f rekeyFlags, w wiring, log *slog.Logger) (*rekeyRig, error) {
	h := &holder{}
	so := serveOptions{store: storePostgres, storeDSNFile: f.dsnFile, storeDataDir: f.dataDir}
	store, closeStore, err := openStoreWith(ctx, so, w, log, h.models)
	if err != nil {
		return nil, err
	}
	runs, closeRuns, err := openIngestStore(ctx, pgLink{dsnFile: f.dsnFile}, w, partRuns)
	if err != nil {
		_ = closeStore()
		return nil, err
	}
	rig := &rekeyRig{store: store, runs: runs, h: h, close: func() { _ = closeRuns(); _ = closeStore() }}
	fl, err := newFollowing(serverPlan{opts: so}, w, h, store, log)
	if err == nil {
		fl.guardRuns(func(ctx context.Context, kg graph.KGID, set kernel.Hash, setNo int64) (int64, error) {
			return ingestsvc.RunBeforeMoveTo(ctx, runs, kg, ingestsvc.Definitions{No: setNo, Hash: set}, 0)
		})
		err = fl.start(ctx)
	}
	if err != nil {
		rig.close()
		return nil, err
	}
	resumeWork(ctx, store, log)
	return rig, nil
}

// ingestRekey opens the stores, takes the lease of the KG, gives the KG the new generation, rewrites its rows and seals.
func ingestRekey(f rekeyFlags, out io.Writer, w wiring) error {
	ctx, stop := commandContext(w)
	defer stop()
	log := slog.New(slog.DiscardHandler)
	rig, err := openRekey(ctx, f, w, log)
	if err != nil {
		return err
	}
	defer rig.close()
	kg, err := rig.store.GetKG(ctx, f.kg)
	if err != nil {
		return err
	}
	key, err := newHashKeys(rig.runs, rig.store, f.hashKeyFile, w, log).load(ctx, true)
	if err != nil {
		return err
	}
	// a run that is going on hashes with the key it began with: the rows it writes would be seen against the other key
	if open, err := ingestsvc.RunWithOtherSet(ctx, rig.runs, kg.ID, kernel.HashBytes([]byte("ingest rekey")), 0); err != nil {
		return err
	} else if open != 0 {
		return kernel.Errorf(kernel.CodeConflict, "run %s of KG %s is not over: stop the runs of the KG (and the sources that start them), then move it", kernel.RunRef(open), kg.Name)
	}
	before, err := rig.runs.HashKeyOf(ctx, kg.ID)
	if err != nil {
		return err
	}
	res, sealed, err := rig.move(ctx, kg, key, w)
	if err != nil {
		return err
	}
	if before.Gen == graph.HashKeyInstall && !res.Changed() {
		fmt.Fprintf(out, "the KG %s is hashed with the hash key of the installation already; no row had another hash\n", kg.Name)
		return nil
	}
	fmt.Fprintf(out, "moved the KG %s to the hash key of the installation: %d objects and %d links with a confidential value were written again%s\n",
		kg.Name, res.Objects, res.Links, sealed)
	fmt.Fprintln(out, "keep a copy of the hash key file somewhere safe: the KG cannot be read into without it, and a new key would hash every confidential value anew")
	return nil
}

// move takes the lease, gives the KG the new generation and rewrites its rows, and seals a version when a row was written.
func (r *rekeyRig) move(ctx context.Context, kg graph.KG, key *secrets.MasterKey, w wiring) (graph.RekeyResult, string, error) {
	res, sealed, err := moveKG(ctx, moveParts{store: r.store, mover: r.runs, reg: r.h.now().reg, clock: w.clock, ids: w.ids}, kg, key)
	if sealed == 0 {
		return res, "", err
	}
	return res, fmt.Sprintf(", sealed version %d", sealed), err
}

// moveParts is what moving a KG to the hash key of the installation works with. The command line and the job of a server (POST /v1/kgs/{kg}/rekeys,
// ADR-0254) move a KG by the same function, over their own stores.
type moveParts struct {
	store graph.Store
	mover graph.HashKeyKeeper
	reg   *model.Registry
	clock kernel.Clock
	ids   kernel.IDGenerator
	tune  rekeyTune
}

// rekeyTune is how a move is cut into steps. The zero value is what a deployment runs; the tests give a small chunk and a function that is told of each chunk written,
// to stop a move between two chunks.
type rekeyTune struct {
	chunkRows  int
	afterChunk func(ctx context.Context)
}

// chunkTold is a store that tells of each chunk written.
type chunkTold struct {
	graph.Store
	after func(ctx context.Context)
}

func (s chunkTold) ApplyChunk(ctx context.Context, w graph.ChunkWrite) error {
	if err := s.Store.ApplyChunk(ctx, w); err != nil {
		return err
	}
	s.after(ctx)
	return nil
}

// moveKG takes the lease, gives the KG the new generation and rewrites its rows, and seals a version when a row was written (its number, else 0). A context
// that ends stops it between the rows it writes: the KG is moved up to there, and the same call again goes on.
func moveKG(ctx context.Context, p moveParts, kg graph.KG, key *secrets.MasterKey) (graph.RekeyResult, int64, error) {
	head, err := p.store.Head(ctx, kg.ID)
	if err != nil {
		return graph.RekeyResult{}, 0, err
	}
	store := p.store
	if p.tune.afterChunk != nil {
		store = chunkTold{Store: store, after: p.tune.afterChunk}
	}
	a, err := graph.NewApplier(store, p.reg, installKeys{key: key}, p.clock, p.ids, graph.Options{Semantic: ingestsvc.Semantic, ChunkRows: p.tune.chunkRows})
	if err != nil {
		return graph.RekeyResult{}, 0, err
	}
	lease, err := a.Acquire(ctx, kg.ID)
	if err != nil {
		return graph.RekeyResult{}, 0, err
	}
	defer func() { _ = a.Release(context.WithoutCancel(ctx), lease) }()
	// the key goes first: a run that starts from now on hashes with the new key, and the rows that are not moved yet are moved before it can apply
	if err := p.mover.MoveHashKey(ctx, kg.ID, head.AppliedSeq); err != nil {
		return graph.RekeyResult{}, 0, err
	}
	res, err := a.Rekey(ctx, kg.ID, lease, graph.NewLegacyKeyProvider())
	if err != nil {
		return res, 0, kernel.Wrap(kernel.CodeOf(err), err, "the KG "+kg.Name+" is moved to the hash key of the installation up to the error; run the command again")
	}
	if !res.Changed() {
		return res, 0, nil
	}
	sr, err := a.Seal(ctx, kg.ID, lease, graph.SealSync)
	if err != nil {
		return res, 0, err
	}
	return res, int64(sr.Version.No), nil
}
