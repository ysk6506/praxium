package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The copy of the KGs into FalkorDB (ADR-0172). The flags are the same for `api serve` (which copies after each run it drives, with
// -source-ingestion), `ingest run` (after each run of the command) and `kg export falkordb` (the whole KG again, on request).

// defaultGraphName is the name of the graph of a KG: {kg} is the name of the KG.
const defaultGraphName = "praxium_{kg}"

type falkorOptions struct {
	addr, passwordFile, user, caFile, graph string
	tls                                     bool
}

func addFalkorFlags(fs *flag.FlagSet, o *falkorOptions) {
	fs.StringVar(&o.addr, "falkordb-addr", "", "copy each KG into FalkorDB at host:port after every run (empty: no copy)")
	fs.StringVar(&o.passwordFile, "falkordb-password-file", "", "-falkordb-addr: the file with the password of FalkorDB (the password is never printed or logged)")
	fs.StringVar(&o.user, "falkordb-user", "", "-falkordb-addr: the user of FalkorDB (Redis ACL); empty logs in with the password alone")
	fs.BoolVar(&o.tls, "falkordb-tls", false, "-falkordb-addr: speak TLS to FalkorDB; the certificate is always checked")
	fs.StringVar(&o.caFile, "falkordb-ca-file", "", "-falkordb-tls: the PEM file of the certificate authority FalkorDB's certificate is checked against (default: the system's)")
	fs.StringVar(&o.graph, "falkordb-graph", defaultGraphName, "-falkordb-addr: the name of the graph of a KG; {kg} is the name of the KG")
}

func (o falkorOptions) enabled() bool { return o.addr != "" }

// config reads the files of the options into the settings of the connection.
func (o falkorOptions) config(d wiring) (falkorsink.Config, error) {
	cfg := falkorsink.Config{Addr: o.addr, User: o.user, TLS: o.tls}
	if o.passwordFile != "" {
		raw, err := d.env.ReadFile(o.passwordFile)
		if err != nil {
			return cfg, kernel.Wrap(falkorsink.CodeConfig, err, "cannot read the password file of FalkorDB")
		}
		cfg.Password = strings.TrimRight(string(raw), "\r\n")
	}
	if o.caFile != "" {
		raw, err := d.env.ReadFile(o.caFile)
		if err != nil {
			return cfg, kernel.Wrap(falkorsink.CodeConfig, err, "cannot read the certificate authority file of FalkorDB")
		}
		cfg.CAPEM = raw
	}
	if !o.tls && o.caFile != "" {
		return cfg, kernel.Errorf(falkorsink.CodeConfig, "-falkordb-ca-file needs -falkordb-tls")
	}
	return cfg, cfg.Check()
}

// graphNameOf is the name of the graph of a KG by the template, which has to hold {kg}: a template without it would put every KG in one graph.
func graphNameOf(template, kg string) (string, error) {
	if template == "" {
		template = defaultGraphName
	}
	if !strings.Contains(template, "{kg}") {
		return "", kernel.Errorf(falkorsink.CodeConfig, "the name of the graph %q has no {kg}: every KG would go into one graph", template)
	}
	name := strings.ReplaceAll(template, "{kg}", kg)
	if len(name) > 128 || strings.ContainsAny(name, "\r\n\x00 ") {
		return "", kernel.Errorf(falkorsink.CodeConfig, "the name of the graph %q is too long or holds a space or a line break", name)
	}
	return name, nil
}

// falkorCopy copies KGs into the graphs of one FalkorDB and keeps what it said of each run, for the report of the command line.
type falkorCopy struct {
	ex       *falkorsink.Exporter
	template string
	kgs      graph.Catalog
	log      *slog.Logger
	mu       sync.Mutex
	last     map[int64]graph.ExportState
}

func newFalkorCopy(o falkorOptions, d wiring, store interface {
	graph.Catalog
	falkorsink.Source
}, keeper graph.ExportKeeper, reg func() *model.Registry, log *slog.Logger) (*falkorCopy, error) {
	cfg, err := o.config(d)
	if err != nil {
		return nil, err
	}
	if _, err := graphNameOf(o.graph, "main"); err != nil {
		return nil, err
	}
	ex := &falkorsink.Exporter{Source: store, Cursors: keeper, Registry: reg, Target: "falkordb:" + o.addr, Clock: d.clock,
		Dial: func(ctx context.Context) (falkorsink.Runner, error) { return falkorsink.Dial(ctx, cfg) }}
	return &falkorCopy{ex: ex, template: o.graph, kgs: store, log: log, last: map[int64]graph.ExportState{}}, nil
}

// export brings the graph of a KG (by id or name) to it, whole when full.
func (c *falkorCopy) export(ctx context.Context, ref string, full bool) (graph.ExportState, error) {
	kg, err := c.kgs.GetKG(ctx, ref)
	if err != nil {
		return graph.ExportState{}, err
	}
	name, err := graphNameOf(c.template, kg.Name)
	if err != nil {
		return graph.ExportState{}, err
	}
	return c.ex.Sync(ctx, kg, name, full)
}

// ended is what follows a run (ingestsvc.Config.Ended): after a run that succeeded the graph is brought to the KG. A failure is told in the
// log and kept for the report; it never changes how the run ended.
func (c *falkorCopy) ended(ctx context.Context, no int64, kg graph.KGID, res ingest.FlowResult) {
	if res.End.Stage != ingest.RunSucceeded {
		return
	}
	out, err := c.export(ctx, kg.String(), false)
	if err != nil && c.log != nil {
		c.log.Warn("praxium could not copy the KG into FalkorDB; the next run catches the graph up", slog.String("kg", kg.String()), slog.String("code", string(kernel.CodeOf(err))))
	}
	c.mu.Lock()
	c.last[no] = out
	c.mu.Unlock()
}

// outcomeOf is what was said of a run, and whether anything was.
func (c *falkorCopy) outcomeOf(no int64) (graph.ExportState, bool) {
	if c == nil {
		return graph.ExportState{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	o, ok := c.last[no]
	delete(c.last, no)
	return o, ok
}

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
		_, _ = fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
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
	keeper, closeRuns, err := openIngestStore(ctx, pgLink{dsnFile: f.dsnFile}, w)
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

// falkorHelpEntries are the help entries of the copy into FalkorDB.
func falkorHelpEntries(out map[string]helpEntry) {
	out["kg export falkordb"] = helpEntry{usage: "usage: praxium kg export falkordb -store-dsn-file FILE -falkordb-addr HOST:PORT [-kg NAME] [flags]", body: `Write a KG into its FalkorDB graph whole: the graph is deleted and made again from the KG.
The KG stays in PostgreSQL; the graph is a copy to read with Cypher (docs/guides/operate-the-server.md, "Exporting to FalkorDB").
Without this command, api serve -source-ingestion and ingest run copy only what changed after each run when -falkordb-addr is given.
`, flags: func() *flag.FlagSet { return newKGExportFlags(&kgExportFlags{}) }}
}
