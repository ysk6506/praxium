package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"iter"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// `praxium bench ingest` (REQ-134, REQ-618, REQ-619, REQ-633, ADR-0189): makes a synthetic source of N objects (racks and the servers mounted
// in them, with their links), reads it into a KG of a PostgreSQL database that was made for the measurement, and measures three runs: the
// first one (everything is new), the one after some of the records changed (read after the cursor, which is what an incremental dataset
// does), and one that reads everything again and finds nothing new (the comparison that goes with an incremental dataset). For each run it
// reports the time of its steps and the memory of this process, with the conditions the numbers were measured under. A number it did not
// measure is never written as one: -estimate-objects adds a line that is marked as an estimate.

const benchHelp = `Measures the ingestion of a synthetic source of N objects: the time of the first run, of a run after some records changed, and of a run that reads
everything again, and the memory of this program in each (docs/guides/scale-measurement.md).
  praxium bench ingest -store-dsn-file <file> -objects N [flags]

The database must be one made for the measurement: the command refuses a database that has runs, and writes a KG (main) of its own.

flags:
  -store-dsn-file FILE   the file with the connection string of the PostgreSQL database (required)
  -objects N             how many objects the source has: racks and servers (default 10000; 100 to 50000000)
  -changed-percent P     how many of the servers change before the second run, in percent (default 1; 1 to 100)
  -skip-full             do not make the third run (the one that reads everything again)
  -estimate-objects M    add a line with the time the first run would take for M objects, if it grew in a line with N; it is marked estimate
  -json                  print the result as one JSON object
`

// The limits of what the command makes.
const (
	benchMinObjects     = 100
	benchMaxObjects     = 50_000_000
	benchDefaultObjects = 10_000
	// benchRackSize is how many servers a rack has, about.
	benchRackSize = 19
)

type benchFlags struct {
	dsnFile                    string
	objects, changed, estimate int
	skipFull, jsonOut          bool
}

func parseBench(args []string) (benchFlags, error) {
	var f benchFlags
	fs := flag.NewFlagSet("bench ingest", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dsnFile, "store-dsn-file", "", "")
	fs.IntVar(&f.objects, "objects", benchDefaultObjects, "")
	fs.IntVar(&f.changed, "changed-percent", 1, "")
	fs.IntVar(&f.estimate, "estimate-objects", 0, "")
	fs.BoolVar(&f.skipFull, "skip-full", false, "")
	fs.BoolVar(&f.jsonOut, "json", false, "")
	if err := fs.Parse(args); err != nil {
		return f, flagProblem(err)
	}
	switch {
	case fs.NArg() > 0:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "bench ingest takes flags only, not %q", fs.Arg(0))
	case f.dsnFile == "":
		return f, kernel.Errorf(kernel.CodeInvalidValue, "bench ingest needs -store-dsn-file <file>: the file with the connection string of the PostgreSQL database made for the measurement")
	case f.objects < benchMinObjects || f.objects > benchMaxObjects:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "-objects is from %d to %d, not %d", benchMinObjects, benchMaxObjects, f.objects)
	case f.changed < 1 || f.changed > 100:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "-changed-percent is from 1 to 100, not %d", f.changed)
	case f.estimate < 0:
		return f, kernel.Errorf(kernel.CodeInvalidValue, "-estimate-objects is more than 0")
	}
	return f, nil
}

// runBench handles `praxium bench`.
func runBench(args []string, stdout, stderr io.Writer, w wiring) int {
	if len(args) < 1 || args[0] != "ingest" {
		fmt.Fprint(stderr, "praxium: bench needs ingest\n"+commandHelps()["bench"].usage+"\nFor details: praxium bench --help\n")
		return exitUsage
	}
	f, err := parseBench(args[1:])
	if err != nil {
		return usageFail(stderr, err, "bench ingest")
	}
	res, err := benchIngest(f, w)
	if err != nil {
		printFailure(stderr, err)
		return exitFailure
	}
	if f.jsonOut {
		text, _ := json.Marshal(res)
		fmt.Fprintln(stdout, string(text))
		return exitOK
	}
	printBench(stdout, res)
	return exitOK
}

func benchHelpEntries(out map[string]helpEntry) {
	out["bench"] = helpEntry{usage: "usage: praxium bench ingest -store-dsn-file <file> -objects N [flags]", body: benchHelp}
	out["bench ingest"] = out["bench"]
}

// The result of a measurement. Every number is measured unless it is under Estimates.
type benchResult struct {
	Conditions benchConditions `json:"conditions"`
	Runs       []benchRun      `json:"runs"`
	Estimates  []benchEstimate `json:"estimates,omitempty"`
}

// benchConditions are what the numbers were measured under (REQ-618): the machine, the program, the database server and its settings, and the size.
type benchConditions struct {
	Program     string            `json:"program"`
	Go          string            `json:"go"`
	OS          string            `json:"os"`
	Arch        string            `json:"arch"`
	CPUs        int               `json:"cpus"`
	Objects     int               `json:"objects"`
	Racks       int               `json:"racks"`
	Servers     int               `json:"servers"`
	Links       int               `json:"links"`
	ChangedPct  int               `json:"changed_percent"`
	PageRows    int               `json:"page_rows"`
	Server      string            `json:"server_version,omitempty"`
	ServerSet   map[string]string `json:"server_settings,omitempty"`
	StartedAt   string            `json:"started_at"`
	Measured    string            `json:"basis"`
	NotMeasured []string          `json:"not_measured"`
}

// benchRun is one run: how it read, the time of each step, and the memory of this program while it went.
type benchRun struct {
	Name         string             `json:"name"`
	Read         string             `json:"read"`
	Stage        string             `json:"stage"`
	Records      int                `json:"records"`
	Seconds      float64            `json:"seconds"`
	Steps        map[string]float64 `json:"steps_seconds"`
	PeakHeapMiB  float64            `json:"peak_heap_mib"`
	PeakRSSMiB   float64            `json:"peak_rss_mib,omitempty"`
	DBSizeMiB    float64            `json:"db_size_mib,omitempty"`
	WALMiB       float64            `json:"wal_mib,omitempty"`
	NewObjects   int                `json:"new_objects"`
	DiffRows     int                `json:"diff_rows"`
	ObjectsPerS  float64            `json:"records_per_second"`
	CoverageNote string             `json:"coverage"`
}

type benchEstimate struct {
	Basis   string  `json:"basis"`
	Objects int     `json:"objects"`
	Seconds float64 `json:"first_run_seconds"`
	Note    string  `json:"note"`
}

// benchSource is the synthetic source: racks, and servers that are mounted in them. The servers are read after a cursor, the racks whole.
const benchSourceJSON = `{"id":"src_bench","name":"bench","adapter":"http","connection":{"base_url":"https://bench.example.test/v1","auth":{"kind":"none"}},"datasets":[
 {"id":"ds_racks","request":{"path":"/racks"},"records_path":"items","natural_key":["rack_id"],
  "columns":[{"name":"rack_id"},{"name":"name"},{"name":"tag"}]},
 {"id":"ds_servers","receive_mode":"incremental","incremental":{"cursor":"changed","param":"changed_since"},"request":{"path":"/servers"},"records_path":"items",
  "natural_key":["asset_id"],
  "columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"name"},{"name":"rack_tag"},{"name":"changed"}]}]}`

const benchMappingJSON = `{"id":"map_bench","feeds":[
 {"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"name"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]}],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_tag"]},"to":{"feed":"f_rack","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`

// benchWorld is the synthetic source's records, made when a page is asked for and kept nowhere: the reader holds a page at a time, as the
// pipeline does, so that what the command measures is the pipeline's memory and not the generator's.
type benchWorld struct {
	racks, servers, stride int
	// changed says that the servers whose number is a multiple of stride have changed since the first run.
	mu      sync.Mutex
	changed bool
}

var (
	benchEarly = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	benchLate  = time.Date(2030, 6, 1, 0, 0, 0, 0, time.UTC)
)

func (b *benchWorld) change() { b.mu.Lock(); b.changed = true; b.mu.Unlock() }

func (b *benchWorld) isChanged() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.changed }

func benchRack(i int) map[string]any {
	return map[string]any{"rack_id": fmt.Sprintf("RK%09d", i), "name": fmt.Sprintf("rack-%09d", i), "tag": fmt.Sprintf("RT%09d", i)}
}

// server is the record of server i; v2 says it is read after it changed.
func (b *benchWorld) server(i int, v2 bool) map[string]any {
	name := fmt.Sprintf("server-%09d", i)
	at := benchEarly.Add(time.Duration(i/1000) * time.Second)
	if v2 {
		name += "-v2"
		at = benchLate.Add(time.Duration(i/1000) * time.Second)
	}
	return map[string]any{"asset_id": fmt.Sprintf("SV%09d", i), "serial": fmt.Sprintf("SN%09d", i), "manufacturer": "Zorvane", "name": name,
		"rack_tag": fmt.Sprintf("RT%09d", i%b.racks), "changed": at.Format(time.RFC3339)}
}

// ReadPages gives the records of a dataset, after the cursor when it is asked to.
func (b *benchWorld) ReadPages(ctx context.Context, _ string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		rb, err := ingest.NewRowBuilder(ds)
		if err != nil {
			yield(ingest.Page{}, err)
			return
		}
		w := ingest.NewPageWriter(ds, opts)
		line := 0
		add := func(rec map[string]any) bool {
			line++
			return w.Add(ctx, rb.Record(rec, line, ""), nil, yield)
		}
		switch ds.ID {
		case "ds_racks":
			for i := 0; i < b.racks; i++ {
				if !add(benchRack(i)) {
					return
				}
			}
		default:
			if !b.servers2(ctx, opts.Since, add) {
				return
			}
		}
		w.Finish(yield, ingest.Completeness{Complete: true})
	}
}

// servers2 gives the servers after the cursor: all of them, or after the first run only the ones that changed, as a source with an index on
// the cursor gives them (the time to find them is not the pipeline's).
func (b *benchWorld) servers2(ctx context.Context, since string, add func(map[string]any) bool) bool {
	changed := b.isChanged()
	after := time.Time{}
	if since != "" {
		t, err := time.Parse(time.RFC3339Nano, since)
		if err == nil {
			after = t
		}
	}
	for i := 0; i < b.servers; i++ {
		if ctx.Err() != nil {
			return false
		}
		v2 := changed && i%b.stride == 0
		if since != "" {
			if !v2 || !benchLate.Add(time.Duration(i/1000)*time.Second).After(after) {
				if i%b.stride != 0 && changed {
					continue
				}
				if !v2 && !changed {
					if !benchEarly.Add(time.Duration(i/1000) * time.Second).After(after) {
						continue
					}
				}
				if !v2 {
					continue
				}
			}
		}
		if !add(b.server(i, v2)) {
			return false
		}
	}
	return true
}

func (b *benchWorld) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return ingest.CheckFirstPage(ctx, b, source, ds)
}

// benchSources is what the runs of the command read by: the plans of the synthetic source and its reader.
type benchSources struct {
	cliSources
}

func benchIngest(f benchFlags, w wiring) (benchResult, error) {
	racks := max(1, f.objects/(benchRackSize+1))
	world := &benchWorld{racks: racks, servers: f.objects - racks, stride: max(1, 100/f.changed)}
	reg, err := model.LoadStandard()
	if err != nil {
		return benchResult{}, err
	}
	src, err := ingest.ParseAdapterSource(strings.NewReader(benchSourceJSON))
	if err != nil {
		return benchResult{}, err
	}
	mp, err := ingest.ParseMapping(strings.NewReader(benchMappingJSON))
	if err != nil {
		return benchResult{}, err
	}
	plans, err := ingest.CompileSet(reg, ingest.DefinitionSet{Sources: []ingest.Source{src}, Mappings: []ingest.Mapping{mp}})
	if err != nil {
		return benchResult{}, err
	}
	ctx, stop := commandContext(w)
	defer stop()
	r := &cliRun{f: ingestFlags{dsnFile: f.dsnFile, kg: graph.MainAlias, jsonOut: true}, w: w, src: src, done: make(chan cliDone, 4)}
	defer r.close()
	r.srcs = &cliSources{plans: plans, reg: reg, source: src.ID, reader: world}
	if err := r.open(ctx); err != nil {
		return benchResult{}, err
	}
	if runs, err := r.runs.ListRuns(ctx, ingest.RunFilter{Limit: 1}); err != nil {
		return benchResult{}, err
	} else if len(runs) > 0 {
		return benchResult{}, kernel.Errorf(kernel.CodeConflict, "the database has runs already: the measurement needs a database made for it, with nothing else in it")
	}
	db, err := openBenchDB(ctx, f.dsnFile, w)
	if err != nil {
		return benchResult{}, err
	}
	defer db.close()
	res := benchResult{Conditions: db.conditions(ctx, f, racks, world.servers, w)}
	steps := []struct {
		name  string
		prep  func()
		read  string
		whole bool
	}{{"first run", nil, "", false}, {"run after a change", world.change, "", false}}
	if !f.skipFull {
		steps = append(steps, struct {
			name  string
			prep  func()
			read  string
			whole bool
		}{"run that reads everything again", nil, "", true})
	}
	for _, st := range steps {
		if st.prep != nil {
			st.prep()
		}
		run, err := benchOne(ctx, r, db, w, st.name, st.whole)
		if err != nil {
			return res, err
		}
		res.Runs = append(res.Runs, run)
	}
	if f.estimate > 0 && len(res.Runs) > 0 {
		first := res.Runs[0]
		res.Estimates = append(res.Estimates, benchEstimate{Basis: "estimate", Objects: f.estimate, Seconds: first.Seconds * float64(f.estimate) / float64(f.objects),
			Note: "the time of the first run if it grew in a line with the objects measured; it is not a measurement, and it says nothing of memory, which is not meant to grow"})
	}
	return res, nil
}

// benchOne makes one run and measures it.
func benchOne(ctx context.Context, r *cliRun, db *benchDB, w wiring, name string, whole bool) (benchRun, error) {
	resetPeakRSS()
	before := db.stats(ctx)
	mem := startSampling()
	start := w.clock.Now()
	var no int64
	var err error
	if whole {
		no, err = r.svc.StartRead(ctx, r.f.kg, r.src.ID, nil, "", true)
	} else {
		no, err = r.svc.Start(ctx, r.f.kg, r.src.ID, nil)
	}
	if err != nil {
		mem.stop()
		return benchRun{}, err
	}
	d := r.wait(no)
	elapsed := w.clock.Now().Sub(start)
	heap := mem.stop()
	if d.err != nil || d.res.End.Stage != ingest.RunSucceeded {
		return benchRun{}, kernel.Errorf(kernel.CodeInternal, "the run %d of the measurement did not succeed: %s %s (%v)", no, d.res.End.Stage, d.res.End.Code, d.err)
	}
	after := db.stats(ctx)
	out := benchRun{Name: name, Stage: string(d.res.End.Stage), Seconds: elapsed.Seconds(), PeakHeapMiB: mib(heap), PeakRSSMiB: mib(peakRSS()), Steps: map[string]float64{}}
	for _, t := range d.res.Times {
		out.Steps[t.Step] = float64(t.Millis) / 1000
	}
	for _, ds := range d.res.Report.Datasets {
		out.Records += ds.Records
		if ds.Read != "" {
			out.Read = ds.Read
		}
		out.CoverageNote += ds.Dataset + ":" + ds.Coverage + " "
	}
	out.CoverageNote = strings.TrimSpace(out.CoverageNote)
	out.NewObjects, out.DiffRows = d.res.Report.Identify.NewObjects, d.res.Report.Diff.Rows
	if out.Seconds > 0 {
		out.ObjectsPerS = float64(out.Records) / out.Seconds
	}
	if before.ok && after.ok {
		out.DBSizeMiB, out.WALMiB = mib(after.size), mib(after.wal-before.wal)
	}
	return out, nil
}

func mib(b uint64) float64 { return float64(b) / (1 << 20) }

// memorySampler follows the biggest heap this program has while a run goes: the heap in use, every 20 milliseconds.
type memorySampler struct {
	done chan struct{}
	peak uint64
	wg   sync.WaitGroup
}

func startSampling() *memorySampler {
	m := &memorySampler{done: make(chan struct{})}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		t := time.NewTicker(20 * time.Millisecond)
		defer t.Stop()
		var ms runtime.MemStats
		for {
			runtime.ReadMemStats(&ms)
			m.peak = max(m.peak, ms.HeapInuse)
			select {
			case <-m.done:
				return
			case <-t.C:
			}
		}
	}()
	return m
}

func (m *memorySampler) stop() uint64 {
	close(m.done)
	m.wg.Wait()
	return m.peak
}

// resetPeakRSS makes the peak of the resident memory of this process start again (Linux; it does nothing elsewhere), and peakRSS reads it.
func resetPeakRSS() { _ = os.WriteFile("/proc/self/clear_refs", []byte("5"), 0o200) }

func peakRSS() uint64 {
	text, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(text), "\n") {
		if rest, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			if kb, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64); err == nil {
				return kb << 10
			}
		}
	}
	return 0
}

// benchDB reads what the database says of itself: its version and settings, its size and how much WAL it wrote.
type benchDB struct {
	pool *pgconn.Pool
}

type benchStats struct {
	ok        bool
	size, wal uint64
}

func openBenchDB(ctx context.Context, dsnFile string, w wiring) (*benchDB, error) {
	dsn, _, err := pgLink{dsnFile: dsnFile}.dsns(w)
	if err != nil {
		return nil, err
	}
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		return nil, err
	}
	return &benchDB{pool: pool}, nil
}

func (b *benchDB) close() { _ = b.pool.Close() }

func (b *benchDB) stats(ctx context.Context) benchStats {
	var s benchStats
	err := b.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var size, wal sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT pg_database_size(current_database()), pg_wal_lsn_diff(pg_current_wal_lsn(), '0/0')::bigint`).Scan(&size, &wal); err != nil {
			return err
		}
		s.size, s.wal = uint64(size.Int64), uint64(wal.Int64)
		return nil
	})
	s.ok = err == nil
	return s
}

func (b *benchDB) conditions(ctx context.Context, f benchFlags, racks, servers int, w wiring) benchConditions {
	c := benchConditions{Program: "praxium " + version, Go: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, CPUs: runtime.NumCPU(), Objects: f.objects,
		Racks: racks, Servers: servers, Links: servers, ChangedPct: f.changed, PageRows: ingest.DefaultPageRows, StartedAt: w.clock.Now().UTC().Format(time.RFC3339),
		Measured: "measured on this machine, with the database server and the settings below",
		NotMeasured: []string{"the time of the questions asked of the KG after the load (REQ-619 gate queries)", "the memory of the database server",
			"the load of a source of a real shape: the records are synthetic, of four columns"}}
	_ = b.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		_ = tx.QueryRowContext(ctx, `SHOW server_version`).Scan(&c.Server)
		c.ServerSet = map[string]string{}
		for _, name := range []string{"shared_buffers", "work_mem", "maintenance_work_mem", "max_wal_size", "synchronous_commit", "max_connections"} {
			var v string
			if err := tx.QueryRowContext(ctx, `SELECT current_setting($1)`, name).Scan(&v); err == nil {
				c.ServerSet[name] = v
			}
		}
		return nil
	})
	return c
}

func printBench(out io.Writer, r benchResult) {
	c := r.Conditions
	writeLine(out, "conditions (%s)", c.Measured)
	writeLine(out, "  %s, %s, %s/%s, %d cpus; database server %s", c.Program, c.Go, c.OS, c.Arch, c.CPUs, orUnknown(c.Server))
	writeLine(out, "  objects %d (racks %d, servers %d), links %d, %d%% of the servers change, pages of %d rows", c.Objects, c.Racks, c.Servers, c.Links, c.ChangedPct, c.PageRows)
	for _, k := range []string{"shared_buffers", "work_mem", "maintenance_work_mem", "max_wal_size", "synchronous_commit", "max_connections"} {
		if v, ok := c.ServerSet[k]; ok {
			writeLine(out, "  %s = %s", k, v)
		}
	}
	for _, run := range r.Runs {
		writeLine(out, "")
		writeLine(out, "%s: %.2f s, %d records read (%s), %.0f records/s", run.Name, run.Seconds, run.Records, orUnknown(run.Read), run.ObjectsPerS)
		writeLine(out, "  new objects %d, rows of the difference %d; coverage %s", run.NewObjects, run.DiffRows, run.CoverageNote)
		writeLine(out, "  memory of this program: heap %.0f MiB at most, resident %.0f MiB at most", run.PeakHeapMiB, run.PeakRSSMiB)
		if run.DBSizeMiB > 0 {
			writeLine(out, "  database: %.0f MiB after the run, %.0f MiB of WAL written by it", run.DBSizeMiB, run.WALMiB)
		}
		for _, step := range ingest.TimedSteps {
			if s, ok := run.Steps[step]; ok {
				writeLine(out, "  %-10s %.2f s", step, s)
			}
		}
	}
	for _, e := range r.Estimates {
		writeLine(out, "")
		writeLine(out, "ESTIMATE, not a measurement: first run for %d objects about %.0f s. %s", e.Objects, e.Seconds, e.Note)
	}
	writeLine(out, "")
	writeLine(out, "not measured: %s", strings.Join(c.NotMeasured, "; "))
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

var _ = ingestsvc.CodeServiceClosed
