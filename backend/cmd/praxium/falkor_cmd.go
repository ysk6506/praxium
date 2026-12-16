package main

import (
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// runKGExport is `praxium kg export falkordb`: the KG is written into its graph whole, as the first copy does, and the graph is made again
// (what a person asks for when the graph was changed by hand or the model changed).
func runKGExport(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) == 0 || args[0] != "falkordb" {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "kg export has one target: falkordb"), "kg export falkordb")
	}
	if len(args) > 1 && helpFlagWord(args[1]) {
		return 0
	}
	f, err := parseKGExport(args[1:])
	if err != nil {
		return usageFail(stderr, err, "kg export falkordb")
	}
	out, err := exportKG(f, w)
	if err != nil {
		// what FalkorDB answered may hold a value it was sent: the words go through the same taking out of the secrets as the cause of a run (ADR-0250)
		_, _ = fmt.Fprintf(stderr, "praxium: %s\n", ingest.CleanCause(errText(err)))
		return exitFailure
	}
	_, _ = fmt.Fprintln(stdout, falkorsink.Line(out))
	return exitOK
}

type kgExportFlags struct {
	falkor           falkorOptions
	dsnFile, dataDir string
	kg               string
}

func newKGExportFlags(f *kgExportFlags) *flag.FlagSet {
	fs := flag.NewFlagSet("kg export falkordb", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dsnFile, "store-dsn-file", "", "the file with the connection string of the PostgreSQL database the KG is in (required)")
	fs.StringVar(&f.dataDir, "data-dir", "", "the data folder of the definitions, when the KG has organization properties")
	fs.StringVar(&f.kg, "kg", "main", "the KG to write, by id or name")
	addFalkorFlags(fs, &f.falkor)
	return fs
}

func parseKGExport(args []string) (kgExportFlags, error) {
	var f kgExportFlags
	fs := newKGExportFlags(&f)
	if err := fs.Parse(args); err != nil {
		return f, flagProblem(err)
	}
	switch {
	case fs.NArg() > 0:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "kg export falkordb takes flags only, not %q", fs.Arg(0))
	case f.dsnFile == "":
		return f, kernel.Errorf(kernel.CodeInvalidValue, "kg export falkordb needs -store-dsn-file")
	case !f.falkor.enabled():
		return f, kernel.Errorf(kernel.CodeInvalidValue, "kg export falkordb needs -falkordb-addr")
	}
	return f, nil
}

func exportKG(f kgExportFlags, w wiring) (graph.ExportState, error) {
	reg, err := loadModel(f.dataDir, w.deps)
	if err != nil {
		return graph.ExportState{}, err
	}
	ctx, stop := commandContext(w)
	defer stop()
	log := slog.New(slog.DiscardHandler)
	so := serveOptions{store: storePostgres, storeDSNFile: f.dsnFile, storeDataDir: f.dataDir}
	store, closeStore, err := openStoreWith(ctx, so, w, log, w.pgModels)
	if err != nil {
		return graph.ExportState{}, err
	}
	defer func() { _ = closeStore() }()
	keeper, closeRuns, err := openIngestStore(ctx, pgLink{dsnFile: f.dsnFile}, w, partRuns)
	if err != nil {
		return graph.ExportState{}, err
	}
	defer func() { _ = closeRuns() }()
	cp, err := newFalkorCopy(f.falkor, w, store, keeper, func() *model.Registry { return reg }, log)
	if err != nil {
		return graph.ExportState{}, err
	}
	return cp.export(ctx, f.kg, true)
}

// runFalkorDB is `praxium falkordb check`: the checks of a real FalkorDB, which the tests (a fake server) cannot make.
func runFalkorDB(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) == 0 || args[0] != "check" {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "falkordb has one command: check"), "falkordb")
	}
	if len(args) > 1 && helpFlagWord(args[1]) {
		return exitOK
	}
	var o falkorOptions
	fs := newFalkorCheckFlags(&o)
	if err := fs.Parse(args[1:]); err != nil {
		return usageFail(stderr, flagProblem(err), "falkordb check")
	}
	if fs.NArg() > 0 {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "falkordb check takes flags only, not %q", fs.Arg(0)), "falkordb check")
	}
	if !o.enabled() {
		return usageFail(stderr, kernel.Errorf(kernel.CodeInvalidValue, "falkordb check needs -falkordb-addr"), "falkordb check")
	}
	cfg, err := o.config(w)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "praxium: %s\n", ingest.CleanCause(errText(err)))
		return exitFailure
	}
	ctx, stop := commandContext(w)
	defer stop()
	report := falkorsink.Check(ctx, cfg, kernel.SystemBytes{})
	_, _ = fmt.Fprintf(stdout, "praxium falkordb check: %s\n", cfg.Addr)
	counts := map[string]int{}
	for _, s := range report.Steps {
		counts[s.Status]++
		_, _ = fmt.Fprintf(stdout, "  %-5s %-22s %s\n", s.Status, s.Name, ingest.CleanCause(s.Detail))
	}
	_, _ = fmt.Fprintf(stdout, "result: %d ok, %d FAIL, %d info\n", counts[falkorsink.StepOK], counts[falkorsink.StepFail], counts[falkorsink.StepInfo])
	if report.Failed() {
		return exitFailure
	}
	return exitOK
}

func newFalkorCheckFlags(o *falkorOptions) *flag.FlagSet {
	fs := flag.NewFlagSet("falkordb check", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.addr, "falkordb-addr", "", "the FalkorDB to check, host:port (required)")
	addFalkorConnectionFlags(fs, o)
	return fs
}

// falkorHelpEntries are the help entries of the copy into FalkorDB.
func falkorHelpEntries(out map[string]helpEntry) {
	out["falkordb"] = helpEntry{usage: "usage: praxium falkordb check -falkordb-addr HOST:PORT [flags]", body: "Checks of a FalkorDB server (praxium falkordb check --help).\n"}
	out["falkordb check"] = helpEntry{usage: "usage: praxium falkordb check -falkordb-addr HOST:PORT [flags]", body: `Try a real FalkorDB with the queries the copy of the KGs sends, before the first copy, and after the server is upgraded.
It makes a graph of its own (praxium_check_...), writes to it and reads it back, and deletes it; no other graph is touched. It says the version of the
server, whether the user may run each command, how the list of the indexes reads, whether a float stays a float and an integer an integer, whether strings
and lists read back as written, and whether the deletes work. The exit code is 1 when a step fails (docs/guides/operate-the-server.md, "Exporting to FalkorDB").
The password is only ever read from a file and is in no line of the output.
`, flags: func() *flag.FlagSet { return newFalkorCheckFlags(&falkorOptions{}) }}
	out["kg export falkordb"] = helpEntry{usage: "usage: praxium kg export falkordb -store-dsn-file FILE -falkordb-addr HOST:PORT [-kg NAME] [flags]", body: `Write a KG into its FalkorDB graph whole: the graph is deleted and made again from the KG.
The KG stays in PostgreSQL; the graph is a copy to read with Cypher (docs/guides/operate-the-server.md, "Exporting to FalkorDB").
Without this command, api serve -source-ingestion and ingest run copy only what changed after each run when -falkordb-addr is given.
`, flags: func() *flag.FlagSet { return newKGExportFlags(&kgExportFlags{}) }}
}
