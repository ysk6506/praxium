package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// `praxium ingest run` on the new flow (ADR-0139): the files of one source are read into a KG of the PostgreSQL store by the service of
// the runs (ADR-0134) as a server drives them, with the file adapter of the new flow and the safeguards of the command line
// (ingest.CommandLinePolicy). The command waits for each run and prints its report and the problems of the source.

// The codes a run of the command line ends with when it does not finish.
const (
	// codeRunLeft is a run that was left where it is (Ctrl-C, another holder took it): the same command goes on with it.
	codeRunLeft kernel.Code = "ingest_run_left"
	// codeOtherSources is a KG that has sources whose definitions the command does not have.
	codeOtherSources kernel.Code = "ingest_other_sources"
)

// cliOwnerPrefix is the start of the name the command line holds runs as: with the name of the computer, so that the same command
// run again on the computer goes on with the run it left, and a server or another computer waits for its lease to run out.
const cliOwnerPrefix = "praxium-cli@"

// cliProblemLines is how many problems of the source a run prints.
const cliProblemLines = 20

// cliSources is what the runs of the command read by (ingestsvc.HeldSources and Setup): the plans, their model and the definition set
// they are of, which the command holds once it followed the definitions as a server does (ADR-0156), and the reader of the files of its
// source. It reads no other source.
type cliSources struct {
	plans  []*ingest.Plan
	reg    *model.Registry
	source string
	reader ingest.PageReader
	bundle *held
	bring  func(ctx context.Context, b *held, kg graph.KGID) error
}

func (c *cliSources) Begin(context.Context) (ingestsvc.Setup, error) { return c, nil }
func (c *cliSources) Plans() []*ingest.Plan                          { return c.plans }
func (c *cliSources) Registry() *model.Registry                      { return c.reg }
func (c *cliSources) Close() error                                   { return nil }

// DefinitionsOf is the definition set the command holds (ingestsvc.HeldSources): its runs all read by it.
func (c *cliSources) DefinitionsOf(ingestsvc.Setup) ingestsvc.Definitions {
	return ingestsvc.Definitions{No: c.bundle.setNo, Hash: c.bundle.setHash}
}

// Bring brings a KG to the definition set the command holds (ingestsvc.HeldSources).
func (c *cliSources) Bring(ctx context.Context, _ ingestsvc.Setup, kg graph.KGID) error {
	if c.bring == nil {
		return nil
	}
	return c.bring(ctx, c.bundle, kg)
}

// hold takes the bundle the command holds once it followed the definitions (ADR-0156). With -data-dir it is the head of the folder's
// definition store, where the two documents were stored, and its plans and model are the run's; without, it is the standard model and the
// set 0, and the plans are those of the two files.
func (c *cliSources) hold(b *held, f *following, folder string) error {
	c.bundle = b
	if f.pg != nil {
		c.bring = f.pg.bringKG
	}
	if folder == "" {
		return nil
	}
	if !hasPlanOf(b.plans, c.source) {
		return kernel.Errorf(kernel.CodeConflict, "the definition store of %s no longer holds source %s with a mapping (another writer changed it); run this again", folder, c.source)
	}
	c.plans, c.reg = b.plans, b.reg
	return nil
}

func (c *cliSources) Reader(source string) (ingest.PageReader, error) {
	if source != c.source {
		return nil, kernel.Errorf(kernel.CodeNotFound, "praxium ingest run reads the files of source %s only, not of source %s", c.source, source)
	}
	return c.reader, nil
}

// cliDone is how a run came out of the service.
type cliDone struct {
	no  int64
	res ingest.FlowResult
	err error
}

// cliRun is one command: what it computes with, the stores it opened and the service that drives its runs.
type cliRun struct {
	f      ingestFlags
	w      wiring
	src    ingest.Source
	srcs   *cliSources
	store  graph.Store
	runs   *pgingest.Store
	svc    *ingestsvc.Service
	falkor *falkorCopy
	owner  string
	done   chan cliDone
	closes []func() error
}

// ingestRun checks the definitions and the files, opens the stores and runs the source as many times as asked, printing each run. It
// gives the problems of the last run.
func ingestRun(f ingestFlags, stdout, stderr io.Writer, w wiring) (int, error) {
	src, mp, err := loadDefinitions(f, w)
	if err != nil {
		return 0, err
	}
	notes, err := checkInputs(src, f.inputs)
	if err != nil {
		return 0, err
	}
	r := &cliRun{f: f, w: w, src: src, done: make(chan cliDone, 4)}
	defer r.close()
	// every mistake of the definitions is told before anything is opened or stored
	if err := r.compile(mp); err != nil {
		return 0, err
	}
	looked, err := checkFiles(context.Background(), src, r.srcs.reader, f.inputs)
	if err != nil {
		return 0, err
	}
	notes = append(notes, looked...)
	if f.dsnFile == "" {
		return 0, inputProblem{"ingest run needs -store-dsn-file <file>: the file with the connection string of the PostgreSQL database the KG is in " +
			"(a data folder no longer holds a KG)"}
	}
	notesOut := stdout
	if f.jsonOut {
		notesOut = stderr
	}
	for _, n := range append(notes, oldFolderNote(f.dataDir)...) {
		_, _ = io.WriteString(notesOut, n+"\n")
	}
	if f.dataDir != "" {
		// the two documents go into the definition store as praxium ingest import puts them, which compiles the set again under the lock
		if err := ingestImport(importFlags{dataDir: f.dataDir, source: f.source, mapping: f.mapping, message: "praxium ingest run", fromRun: true}, notesOut, w); err != nil {
			return 0, err
		}
	}
	ctx, stop := commandContext(w)
	defer stop()
	if err := r.open(ctx); err != nil {
		return 0, err
	}
	return r.loop(ctx, stdout)
}

// codeFileNotRead is a file of a dataset that cannot be read as the dataset says (it cannot be opened, or is not UTF-8).
const codeFileNotRead kernel.Code = "ingest_file_not_read"

// checkFiles reads the first page of the file of every dataset given, before anything is opened or stored: a file that cannot be read
// stops the command with what the reader says (the encoding and what to do about it), and a file whose header lacks a column the dataset
// declares is a note with the columns the header has (and a delimiter it seems to use): the run leaves that dataset out.
func checkFiles(ctx context.Context, src ingest.Source, reader ingest.PageReader, inputs inputList) ([]string, error) {
	var notes []string
	for _, ds := range src.Datasets {
		if _, given := inputs[ds.ID]; !given {
			continue
		}
		res := ingest.CheckFirstPage(ctx, reader, src.ID, ds)
		switch {
		case res.Kind == ingest.CheckOK:
		case res.Kind == ingest.CheckConfig && strings.HasPrefix(res.Message, "the file lacks the columns"):
			notes = append(notes, "note: dataset "+ds.ID+" is not read in this run (shape_changed): "+res.Message)
		default:
			return nil, kernel.Errorf(codeFileNotRead, "dataset %s: %s", ds.ID, strings.TrimPrefix(res.Message, "dataset "+ds.ID+": "))
		}
	}
	return notes, nil
}

// commandContext is the context of the command: it ends on Ctrl-C (and the stop signal), which leaves the run where it is. The
// watch of the signals lasts as long as the process (one command); the function given ends a context of the command's own.
func commandContext(w wiring) (context.Context, context.CancelFunc) {
	base := context.Background()
	if w.signals != nil {
		base, _ = w.signals()
	}
	return context.WithCancel(base)
}

// oldFolderNote says that a data folder holds the KG and the state of an older `ingest run`, which this version does not read.
func oldFolderNote(dir string) []string {
	if dir == "" {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, ingest.StateFileName)); err != nil {
		return nil
	}
	return []string{"note: " + dir + " holds the KG and the ingestion state of an older praxium ingest run (the built-in file store), which this version " +
		"neither reads nor changes; the run reads into PostgreSQL, and the folder keeps only its definitions and secrets"}
}

// compile makes the plans the runs compute with, reading and changing nothing: of the two files alone with the standard model, or, with
// -data-dir, of every source and mapping of the definition store with the two files in place of the items of their ids, with the model of
// the folder (its organization properties). That is the set the folder holds once the two are stored.
func (r *cliRun) compile(mp ingest.Mapping) error {
	r.srcs = &cliSources{source: r.src.ID, reader: fileReader(r.f, r.w)}
	reg, err := loadModel(r.f.dataDir, r.w.deps)
	if err != nil {
		return err
	}
	r.srcs.reg = reg
	set := ingest.DefinitionSet{Sources: []ingest.Source{r.src}, Mappings: []ingest.Mapping{mp}}
	if r.f.dataDir != "" && definitionsExist(r.f.dataDir) {
		st, err := openModelState(r.f.dataDir, true, r.w.deps)
		if err != nil {
			return err
		}
		stored, err := readStoredIngestion(context.Background(), st)
		if err != nil {
			return err
		}
		set = stored.with(r.src, mp)
	}
	r.srcs.plans, err = ingest.CompileSet(reg, set)
	return err
}

// fileReader is the file adapter of the new flow over the -input files, opened by the root.
func fileReader(f ingestFlags, w wiring) ingest.PageReader {
	opener := w.open
	if opener == nil {
		opener = func(p string) (io.ReadCloser, error) { return openTruth(w, p) }
	}
	return filePages(opener, f.inputs)
}

// open opens the store of the KGs and the record of runs on the database of -store-dsn-file, follows the definitions of -data-dir as a
// server follows the head when it starts (ADR-0152, ADR-0156), and makes the service of the runs over them.
func (r *cliRun) open(ctx context.Context) error {
	log := slog.New(slog.DiscardHandler)
	h := &holder{}
	so := serveOptions{store: storePostgres, storeDSNFile: r.f.dsnFile, storeDataDir: r.f.dataDir}
	store, closeStore, err := openStoreWith(ctx, so, r.w, log, h.models)
	if err != nil {
		return err
	}
	r.store, r.closes = store, append(r.closes, closeStore)
	kgs, ok := store.(ingestsvc.KGs)
	if !ok {
		return kernel.Errorf(kernel.CodeInternal, "the store of the KGs has no staged apply, which the runs of the sources need")
	}
	runs, closeRuns, err := openIngestStore(ctx, pgLink{dsnFile: r.f.dsnFile}, r.w)
	if err != nil {
		return err
	}
	r.runs, r.closes = runs, append(r.closes, closeRuns)
	if err := r.follow(ctx, so, h, store, log); err != nil {
		return err
	}
	if err := r.checkSources(ctx); err != nil {
		return err
	}
	r.owner = cliOwner(r.w)
	var ended func(context.Context, int64, graph.KGID, ingest.FlowResult)
	if r.f.falkor.enabled() {
		if r.falkor, err = newFalkorCopy(r.f.falkor, r.w, kgs, runs, func() *model.Registry { return r.srcs.reg }, log); err != nil {
			return err
		}
		ended = r.falkor.ended
	}
	r.svc, err = ingestsvc.New(ctx, ingestsvc.Config{Ended: ended, Store: runs, KGs: kgs, Sources: r.srcs, Registry: r.srcs.reg, Keys: graph.NewTestKeyProvider(ingestHashKey),
		Clock: r.w.clock, IDs: r.w.ids, Owner: r.owner, Guards: cliGuards(runs),
		Done: func(no int64, res ingest.FlowResult, err error) { r.done <- cliDone{no: no, res: res, err: err} }})
	return err
}

// follow follows the definitions of the folder (none: the standard model alone) over the store, guarded by the runs of its KGs that are
// not over, ends the work a server left half done, and holds the bundle for the runs.
func (r *cliRun) follow(ctx context.Context, so serveOptions, h *holder, store graph.Store, log *slog.Logger) error {
	f, err := newFollowing(serverPlan{opts: so}, r.w, h, store, log)
	if err != nil {
		return err
	}
	f.guardRuns(func(ctx context.Context, kg graph.KGID, set kernel.Hash) (int64, error) {
		return ingestsvc.RunWithOtherSet(ctx, r.runs, kg, set, 0)
	})
	if err := f.start(ctx); err != nil {
		return err
	}
	resumeWork(ctx, store, log)
	return r.srcs.hold(h.now(), f, r.f.dataDir)
}

// hasPlanOf says whether the plans have one of the source.
func hasPlanOf(plans []*ingest.Plan, source string) bool {
	for _, p := range plans {
		if p.Source.ID == source {
			return true
		}
	}
	return false
}

// close closes the service, then the record of runs and the store.
func (r *cliRun) close() {
	if r.svc != nil {
		_ = r.svc.Close(time.Minute)
	}
	for i := len(r.closes) - 1; i >= 0; i-- {
		_ = r.closes[i]()
	}
}

// checkSources refuses a KG that has sources the plans do not have: the computation of a run reads the records of every source of its
// KG by its own mapping (D3), so it would leave theirs out.
func (r *cliRun) checkSources(ctx context.Context) error {
	kg, err := r.store.GetKG(ctx, r.f.kg)
	if kernel.CodeOf(err) == graph.CodeKGNotFound {
		return nil // the service makes main, and says that another KG is not there
	}
	if err != nil {
		return err
	}
	put, err := r.runs.SourcesOf(ctx, kg.ID)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, p := range r.srcs.plans {
		have[p.Source.ID] = true
	}
	var missing []string
	for id := range put {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	sort.Strings(missing)
	return kernel.Errorf(codeOtherSources, "KG %s has the sources %s besides, whose definitions this command does not have: give -data-dir with the folder "+
		"whose definition store holds them (the folder of the server), so that the run computes with them", r.f.kg, strings.Join(missing, ", "))
}

// cliOwner is the name the command line holds runs as.
func cliOwner(w wiring) string {
	hostname := w.hostname
	if hostname == nil {
		hostname = os.Hostname
	}
	if host, err := hostname(); err == nil && host != "" && instanceWord.MatchString(host) {
		return cliOwnerPrefix + host
	}
	return cliOwnerPrefix + "localhost"
}

// cliGuards gives each run the safeguards with the policy of the command line (ingestion-service.md 7.4): a mass loss and a run with no
// dataset read stop it, unless -accept names them.
func cliGuards(live ingest.LiveCounter) func(accept []string) ingest.Guard {
	return func(accept []string) ingest.Guard {
		policy, err := ingest.CommandLinePolicy(accept)
		if err != nil {
			return &ingest.Safeguard{Live: live}
		}
		return &ingest.Safeguard{Policy: policy, Live: live}
	}
}

// loop runs the source as many times as asked; a run that does not succeed ends the command.
func (r *cliRun) loop(ctx context.Context, stdout io.Writer) (int, error) {
	problems := 0
	for i := 0; i < r.f.times; i++ {
		no, err := r.start(ctx, stdout)
		if err != nil {
			return 0, err
		}
		d := r.wait(no)
		if problems, err = r.print(ctx, stdout, d); err != nil {
			return 0, err
		}
	}
	if !r.f.jsonOut {
		printEnd(stdout, problems, r.f)
	}
	return problems, nil
}

// start starts a run of the source, or goes on with the one an earlier command on this computer left.
func (r *cliRun) start(ctx context.Context, out io.Writer) (int64, error) {
	no, err := r.svc.Start(ctx, r.f.kg, r.src.ID, acceptList(r.f.accept))
	existing, open := ingestsvc.ExistingRun(err)
	if !open {
		return no, err
	}
	mine, err := r.runs.RunsToTakeOver(ctx, r.owner)
	if err != nil {
		return 0, err
	}
	if !containsRun(mine, existing) {
		return 0, kernel.Errorf(ingest.CodeRunOpen, "source %s has the run %d, which is not over and is held by a server or by praxium ingest run on another computer: "+
			"it can be taken over once its lease runs out (about a minute after its holder stopped); run this again then", r.src.ID, existing)
	}
	if !r.f.jsonOut {
		writeLine(out, "note: going on with the run %d of source %s, which an earlier praxium ingest run on this computer left (it keeps what it received and accepted)",
			existing, r.src.ID)
	}
	taken, err := r.svc.TakeOver(ctx)
	if err != nil {
		return 0, err
	}
	if !containsRun(taken, existing) {
		return 0, kernel.Errorf(ingest.CodeRunOpen, "the run %d of source %s ended or was taken over by another holder in the meantime; run this again", existing, r.src.ID)
	}
	return existing, nil
}

func containsRun(nos []int64, no int64) bool {
	for _, n := range nos {
		if n == no {
			return true
		}
	}
	return false
}

// wait waits for the service to be done with the run.
func (r *cliRun) wait(no int64) cliDone {
	for d := range r.done {
		if d.no == no {
			return d
		}
	}
	return cliDone{no: no}
}

// print prints a run and says whether the command goes on: it gives the problems of a run that succeeded, and an error for one that
// did not.
func (r *cliRun) print(ctx context.Context, out io.Writer, d cliDone) (int, error) {
	rec, err := r.runs.ReadRun(ctx, d.no)
	if err != nil {
		rec = ingest.RunRecord{No: d.no, Source: r.src.ID}
	}
	list, total, perr := r.runs.SourceProblems(ctx, rec.KG, r.src.ID, cliProblemLines)
	if perr != nil {
		list, total = nil, 0
	}
	shown := cliShown{no: d.no, source: r.src.ID, kg: r.f.kg, res: d.res, problems: list, total: total}
	if o, ok := r.falkor.outcomeOf(d.no); ok {
		shown.falkor = &o
	}
	if r.f.jsonOut {
		printRunJSON(out, shown)
	} else {
		printRun(out, shown)
	}
	return runOutcome(d)
}

// runOutcome is the problems of a run that succeeded, or why the command stops.
func runOutcome(d cliDone) (int, error) {
	end := d.res.End
	switch {
	case end.Stage == ingest.RunSucceeded:
		return reportProblems(d.res.Report), nil
	case end.Code == string(ingest.CodeGuardStop) && stageLimitStopped(end.Verdict):
		return 0, stageLimitError(d.no)
	case end.Code == string(ingest.CodeGuardStop):
		return 0, kernel.Errorf(ingest.CodeGuardStop, "the safeguards stopped the run %d before it applied anything (the guard lines above say why); "+
			"to let it apply, run again with -accept %s", d.no, strings.Join(stoppedBy(end.Verdict), ","))
	case end.Stage != "":
		return 0, kernel.Errorf(kernel.Code(orText(end.Code, "ingest_run_failed")), "the run %d ended as %s: %s", d.no, end.Stage, orText(end.Reason, "no reason given"))
	}
	why := map[string]string{
		ingest.LeftShutdown:  "it was stopped (Ctrl-C); run the same command again on this computer to go on with it",
		ingest.LeftLeaseLost: "another praxium ingest run or a server took it over",
		ingest.LeftOver:      "another holder ended it",
	}[d.res.Left]
	if why == "" {
		why = "it waits (" + d.res.Left + "); run the same command again later to go on with it"
	}
	if d.err != nil && d.res.Left == ingest.LeftStuck {
		why = "it could not go on (" + errText(d.err) + "); run the same command again to try again"
	}
	return 0, kernel.Errorf(codeRunLeft, "the run %d is left where it is: %s", d.no, why)
}

func orText(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// reportProblems is every problem a run counted.
func reportProblems(r ingest.RunReport) int {
	n := 0
	for _, p := range r.Problems {
		n += p.Count
	}
	return n
}
