package kgsql

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"github.com/lib/pq"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"github.com/ysk6506/praxium/backend/internal/query"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

// The measurement of ADR-0215: the time of neighbors and reach as the number of the objects of the KG grows. It asserts nothing, so it runs only when -nb.scale is
// given (go test ./internal/kgsql -run Measure -args -nb.scale=20000 -nb.plans=/some/dir).
var (
	nbScale  = flag.Int64("nb.scale", 0, "the scale of the generated world the measurement runs on (0: the measurement is skipped)")
	nbRuns   = flag.Int("nb.runs", 20, "how many starts each caller walks from")
	nbPlans  = flag.String("nb.plans", "", "a folder to write the plans of EXPLAIN (ANALYZE, BUFFERS) into")
	nbKeep   = flag.String("nb.keep", "", "keep the database of the world under this name when the run ends")
	nbUse    = flag.String("nb.use", "", "read the world in the database of this name (kept by an earlier run) instead of generating one")
	nbRemake = flag.Bool("nb.remake", false, "make the query schemas of the kept world again from this build (the functions of the graph, for one) before the measurement")
	nbPad    = flag.Int("nb.pad", 0, "add this many copies of the registry rows and the link rows of the world (not linked to the world), to make the KG as large as many worlds are")
	nbLoad   = flag.Bool("nb.loadonly", false, "load the world (with nb.keep) and stop before the measurement")
	nbStart  = flag.String("nb.starts", "", "a file of the refs the walks start from, one to a line (the starts that the world does not have are left out)")
	nbOld    = flag.Int("nb.old", 0, "how many starts the old statement walks from at most (0: all of them)")
)

// nbRig is the rig of the measurement: a world that is generated and loaded, or the one an earlier run kept.
func nbRig(t *testing.T) *rig {
	t.Helper()
	ctx := context.Background()
	if *nbUse != "" {
		reg, err := model.LoadStandard()
		if err != nil {
			t.Fatal(err)
		}
		defs := reg.Definitions().Clone()
		markName(&defs)
		if reg, err = model.NewRegistry(defs); err != nil {
			t.Fatal(err)
		}
		base, _ := kernel.LookupEnv(pgconn.TestDSNEnv)
		dsn := pgconn.WithDatabase(base, *nbUse)
		if *nbRemake {
			search, err := pgschema.DefaultSearchSet(reg)
			if err != nil {
				t.Fatal(err)
			}
			store, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, LeaseClock: pgstore.LeaseClockCaller, Models: func(kernel.Hash) (pgstore.SchemaModel, error) {
				return pgstore.SchemaModel{Registry: reg, Search: search, WithStats: true}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			done, err := store.AdjustOldSchemas(ctx)
			t.Logf("the query schemas are made again: %+v %v", done, err)
			_ = store.Close()
		}
		pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pool.Close() })
		clock := kernel.NewManualClock(rigStart)
		if err := queryexec.Harden(ctx, pool.DB()); err != nil {
			t.Fatal(err)
		}
		exec, err := queryexec.New(ctx, queryexec.Config{Pool: pool, Audit: queryexec.NewMemoryAudit(0), Clock: clock})
		if err != nil {
			t.Fatal(err)
		}
		rd, err := New(Config{Exec: exec, Registry: reg, Resolve: Catalog(pool), Clock: clock})
		if err != nil {
			t.Fatal(err)
		}
		return &rig{t: t, reg: reg, pool: pool, rd: rd, exec: exec, clock: clock, dsn: dsn}
	}
	rigBatchItems = 5000
	r := newRigWith(t, 7, *nbScale, markName)
	if *nbKeep != "" {
		t.Cleanup(func() {
			// the database is renamed, so that the drop of the test finds nothing to drop
			adm, err := sql.Open("postgres", r.dsn)
			if err != nil {
				return
			}
			defer func() { _ = adm.Close() }()
			var name string
			if err := adm.QueryRowContext(ctx, "SELECT current_database()").Scan(&name); err != nil {
				return
			}
			base, _ := kernel.LookupEnv(pgconn.TestDSNEnv)
			maint, err := sql.Open("postgres", base)
			if err != nil {
				return
			}
			defer func() { _ = maint.Close() }()
			for i := 0; i < 20; i++ {
				_, _ = maint.ExecContext(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name)
				if _, err := maint.ExecContext(ctx, `ALTER DATABASE "`+name+`" RENAME TO "`+*nbKeep+`"`); err == nil {
					return
				}
				time.Sleep(500 * time.Millisecond)
			}
			t.Logf("cannot keep the database %s", name)
		})
	}
	return r
}

func nbScaleGiven() bool {
	given := false
	flag.Visit(func(f *flag.Flag) { given = given || f.Name == "nb.scale" || f.Name == "nb.use" })
	return given
}

type nbTimes struct{ total, slowest time.Duration }

func (n *nbTimes) add(d time.Duration) {
	n.total += d
	n.slowest = max(n.slowest, d)
}

// over says the times as the total, the mean of the runs and the slowest.
func (n nbTimes) over(runs int) string {
	if runs == 0 {
		return "not run"
	}
	return fmt.Sprintf("%v each, %v slowest", (n.total / time.Duration(runs)).Round(100*time.Microsecond), n.slowest.Round(time.Millisecond))
}

// [REQ-134]
func TestMeasureNeighborsAndReachByTheNumberOfObjects(t *testing.T) {
	if !nbScaleGiven() {
		t.Skip("the measurement asserts nothing and runs only when -nb.scale is given (ADR-0215 measures it by hand)")
	}
	ctx := context.Background()
	began := time.Now()
	r := nbRig(t)
	t.Logf("the world is ready: %v", time.Since(began).Round(time.Second))
	if *nbLoad {
		return
	}
	tg, err := r.rd.cfg.Resolve(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	store := pgschema.QuoteIdent(pgschema.SchemaName(tg.No))
	db, err := sql.Open("postgres", r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	count := func(q string, args ...any) (n int64) {
		if err := db.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	padWorld(t, ctx, db, store, *nbPad)
	objects := count("SELECT count(*) FROM " + store + ".object WHERE retired_seq IS NULL")
	links := count("SELECT count(*) FROM " + store + ".link")
	t.Logf("objects %d, links %d", objects, links)
	if _, err := db.ExecContext(ctx, "ANALYZE"); err != nil {
		t.Fatal(err)
	}

	// the starts: objects with a few links, picked by a hash of the ref so that the pick does not follow the order of the tables
	var starts []string
	rows, err := db.QueryContext(ctx, `SELECT o.ref FROM `+store+`.object o JOIN (SELECT src AS id, count(*) c FROM `+store+`.link GROUP BY src) d ON d.id = o.obj_no
		WHERE o.retired_seq IS NULL AND o.obj_no < 1000000 AND d.c BETWEEN 2 AND 40 AND NOT $2::boolean ORDER BY md5(o.ref) LIMIT $1`, *nbRuns, *nbStart != "")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			t.Fatal(err)
		}
		starts = append(starts, ref)
	}
	_ = rows.Close()
	if *nbStart != "" {
		raw, err := os.ReadFile(*nbStart)
		if err != nil {
			t.Fatal(err)
		}
		starts = starts[:0]
		for _, line := range strings.Split(string(raw), "\n") {
			ref, _, _ := strings.Cut(line, "\t")
			if ref == "" {
				continue
			}
			var n int
			if err := db.QueryRowContext(ctx, `SELECT count(*) FROM `+store+`.object WHERE ref = $1 AND retired_seq IS NULL`, ref).Scan(&n); err == nil && n == 1 {
				starts = append(starts, ref)
			}
		}
		starts = starts[:min(len(starts), *nbRuns)]
	}
	if len(starts) == 0 {
		t.Fatal("no start")
	}
	var linkType string
	if err := db.QueryRowContext(ctx, `SELECT lt.name FROM (SELECT type_no, count(*) c FROM `+store+`.link GROUP BY type_no ORDER BY c DESC LIMIT 1) x
		JOIN `+store+`.model_link_type lt ON lt.link_type_no = x.type_no`).Scan(&linkType); err != nil {
		t.Fatal(err)
	}
	t.Logf("link type for reach: %s", linkType)

	// the scoped caller: the names of the starts and of the objects they link to, and 200 others
	names := map[string]bool{}
	common := query.Common{KG: "main"}
	for _, s := range starts {
		in := query.NeighborsInput{Common: common, ObjectID: s, Direction: "both", MaxSteps: 1}
		in.Limit, in.Shape = query.MaxLimit, query.ShapeItems
		a, err := r.rd.Neighbors(ctx, everything, in)
		if err != nil {
			t.Fatal(err)
		}
		names[a.Data.Object.DisplayName] = true
		for _, it := range a.Data.Items {
			names[it.PeerDisplayName] = true
		}
	}
	rows, err = db.QueryContext(ctx, `SELECT name FROM `+store+`.object WHERE retired_seq IS NULL ORDER BY md5(ref) LIMIT 200`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names[n] = true
	}
	_ = rows.Close()
	var list []string
	for n := range names {
		list = append(list, n)
	}
	sort.Strings(list)
	scoped := kgread.Who{Account: "tester", Grade: model.SensitivityConfidential, Scope: model.NewRowScope(r.reg, []model.ScopeRule{{Conditions: map[string][]string{"name": list}}})}
	t.Logf("the scoped caller reads %d names", len(list))

	callers := []struct {
		name string
		who  kgread.Who
	}{{"unscoped", everything}, {"scoped", scoped}}
	var report strings.Builder
	report.WriteString(fmt.Sprintf("scale %d: %d objects, %d links, %d starts\n", *nbScale, objects, links, len(starts)))
	for _, c := range callers {
		if *nbPlans != "" {
			report.WriteString(fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) %s, 2 steps from the first start:%s\n", c.name, r.writePlans(t, ctx, tg, c.name, c.who, common, starts[0], linkType)))
		}
		for _, steps := range []int{2, 3} {
			var oldT, newT, sameT nbTimes
			var items, oldRuns int
			oldTimedOut := false
			for i, s := range starts {
				in := query.NeighborsInput{Common: common, ObjectID: s, Direction: "both", MaxSteps: steps}
				in.Limit, in.Shape = 100, query.ShapeItems
				runOld := *nbOld == 0 || c.who.Scope == nil || i < *nbOld
				if i == 0 { // the first call of the session makes its plans
					_, _ = r.rd.Neighbors(ctx, c.who, in)
				}
				var oa query.Answer[query.NeighborsData]
				if runOld && !oldTimedOut {
					at := time.Now()
					var err error
					if oa, err = r.rd.oldNeighbors(ctx, c.who, in); err != nil {
						// the old statement of a scoped caller passes every object of the KG at each step: it can be over the time limit of the channel
						var refused *kgread.QueryRefused
						if errors.As(err, &refused) && refused.Reason == string(queryexec.ReasonTimeout) {
							oldTimedOut = true
							t.Logf("old %s steps %d from %s: %v", c.name, steps, s, err)
						} else {
							t.Fatal(err)
						}
					} else {
						oldT.add(time.Since(at))
						oldRuns++
					}
					runOld = !oldTimedOut
				} else {
					runOld = false
				}
				at := time.Now()
				na, err := r.rd.Neighbors(ctx, c.who, in)
				if err != nil {
					t.Fatal(err)
				}
				d := time.Since(at)
				newT.add(d)
				if runOld {
					sameT.add(d)
				}
				if d > 300*time.Millisecond {
					t.Logf("slow new: %s steps %d from %s: %v, %d items", c.name, steps, s, d, len(na.Data.Items))
				}
				if runOld && (show(t, oa.Data) != show(t, na.Data) || show(t, oa.Meta.ResultComplete) != show(t, na.Meta.ResultComplete)) {
					t.Errorf("%s steps %d from %s: the old and the new answers differ", c.name, steps, s)
				}
				items += na.Meta.ResultComplete.Total
			}
			report.WriteString(fmt.Sprintf("neighbors %s steps %d (%d links walked in all): old (%d starts%s) %v | new, the same starts %v | new, all %d starts %v\n", c.name, steps, items, oldRuns, map[bool]string{true: ", then over the time limit", false: ""}[oldTimedOut], oldT.over(oldRuns), sameT.over(oldRuns), len(starts), newT.over(len(starts))))
		}
		var reachT, pathT nbTimes
		reached, reachRuns, reachSlow, paths := 0, 0, "", 0
		for _, s := range starts {
			in := query.ReachInput{Common: common, ObjectID: s, LinkTypes: []string{linkType}, Direction: "both", MaxDepth: 3}
			at := time.Now()
			a, err := r.rd.Reach(ctx, c.who, in)
			var refused *kgread.QueryRefused
			if errors.As(err, &refused) && refused.Reason == string(queryexec.ReasonTimeout) {
				reachSlow = fmt.Sprintf(", then over the time limit (%v)", time.Since(at).Round(time.Second))
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if reachRuns > 0 || len(starts) == 1 { // the first call of the session makes its plans
				reachT.add(time.Since(at))
			}
			reachRuns++
			reached += len(a.Data.Items)
			// the path from the start to the object farthest away that the reach found: the function of the graph that saved queries and agents call
			if len(a.Data.Items) == 0 {
				continue
			}
			far := a.Data.Items[len(a.Data.Items)-1].ObjectID
			at = time.Now()
			res, err := r.exec.Run(ctx, queryexec.Request{Caller: queryexec.Caller{Account: c.who.Account}, Path: queryexec.PathBuiltin, Channel: queryexec.ChannelREST, KGNo: tg.No, Grade: c.who.Grade, Scope: c.who.Scope,
				SQL: "SELECT step, id, via FROM shortest_path((SELECT id FROM object WHERE ref = $1), (SELECT id FROM object WHERE ref = $2), ARRAY['" + linkType + "'], 'both', 8) ORDER BY step", Args: []any{s, far}})
			if err != nil {
				var xe *queryexec.Error
				if errors.As(err, &xe) && xe.Reason == queryexec.ReasonTimeout {
					reachSlow += ", shortest_path over the time limit"
					break
				}
				t.Fatal(err)
			}
			if len(res.Rows) == 0 {
				t.Errorf("%s: no path from %s to %s though the reach found it", c.name, s, far)
			}
			if paths > 0 {
				pathT.add(time.Since(at))
			}
			paths++
		}
		report.WriteString(fmt.Sprintf("reach %s depth 3 both (%d objects in all, %d starts%s): %s\n", c.name, reached, reachRuns, reachSlow, reachT.over(max(reachRuns-1, 0)+btoi(len(starts) == 1))))
		report.WriteString(fmt.Sprintf("shortest_path %s to the farthest object reached (%d paths): %s\n", c.name, paths, pathT.over(max(paths-1, 0))))
	}
	fmt.Print(report.String())
	if *nbPlans != "" {
		_ = os.WriteFile(fmt.Sprintf("%s/report-%d.txt", *nbPlans, *nbScale), []byte(report.String()), 0o644)
	}
}

// writePlans writes the plans of EXPLAIN (ANALYZE, BUFFERS) of the old and the new statement of the walk and of the statements that reach makes for one start.
func (r *rig) writePlans(t *testing.T, ctx context.Context, tg Target, name string, who kgread.Who, common query.Common, start, linkType string) string {
	t.Helper()
	in := query.NeighborsInput{Common: common, ObjectID: start, Direction: "both", MaxSteps: 2}
	in.Limit, in.Shape = 100, query.ShapeItems
	w, err := r.rd.planWalk(in)
	if err != nil {
		t.Fatal(err)
	}
	f, err := r.rd.begin(ctx, who, in.Common)
	if err != nil {
		t.Fatal(err)
	}
	took := ""
	for _, v := range []string{"old", "new"} {
		b := &binder{}
		var sql string
		if v == "old" {
			sql = r.rd.oldWalkSQL(f, in, w, b)
		} else {
			sql = r.rd.walkSQL(f, in, w, b)
		}
		plan := r.explain(t, ctx, tg, who, sql, b.args)
		_ = os.WriteFile(fmt.Sprintf("%s/neighbors-%s-%s-%d.txt", *nbPlans, v, name, *nbScale), []byte(plan), 0o644)
		buffers := ""
		for _, line := range strings.Split(plan, "\n") {
			if buffers == "" && strings.HasPrefix(strings.TrimSpace(line), "Buffers:") {
				buffers = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "Buffers:"))
			}
			if strings.HasPrefix(line, "Execution Time:") {
				took += fmt.Sprintf(" %s %s (buffers %s);", v, strings.TrimSpace(strings.TrimPrefix(line, "Execution Time:")), buffers)
			}
		}
	}
	// the statement one level of reach makes: the links of the start in the direction both, in the form the function builds
	var no int64
	if err := r.admin(t).QueryRowContext(ctx, `SELECT obj_no FROM `+pgschema.QuoteIdent(pgschema.SchemaName(tg.No))+`.object WHERE ref = $1`, start).Scan(&no); err != nil {
		t.Fatal(err)
	}
	view := linkType
	out := "SELECT e.src, e.dst, '" + view + "'::text AS via FROM " + view + " e"
	level := "SELECT COALESCE(array_agg(n.id ORDER BY n.id), '{}'::bigint[]) FROM (SELECT DISTINCT x.dst AS id FROM (SELECT src, dst, via FROM (" + out + ") z UNION ALL SELECT dst, src, via FROM (" + out +
		") z) x LEFT JOIN unnest($2::bigint[]) v(id) ON v.id = x.dst WHERE x.src = ANY($1::bigint[]) AND v.id IS NULL LIMIT $3) n"
	level_sql := level
	plan := r.explain(t, ctx, tg, who, level, []any{fmt.Sprintf("{%d}", no), fmt.Sprintf("{%d}", no), 200000})
	_ = os.WriteFile(fmt.Sprintf("%s/reach-level-%s-%d.txt", *nbPlans, name, *nbScale), []byte(plan), 0o644)
	stmt, stmtArgs := queryexec.Reach{Ref: start, Edges: []string{linkType}, Direction: "both", MaxDepth: 3}.Statement()
	_ = os.WriteFile(fmt.Sprintf("%s/reach-statement-%s-%d.txt", *nbPlans, name, *nbScale), []byte(r.explain(t, ctx, tg, who, stmt, stmtArgs)), 0o644)
	// the levels of a reach of depth 3, one by one: how long each takes and how many objects it reaches
	r.inRole(t, ctx, tg, who, func(tx *sql.Tx) {
		front, seen := []int64{no}, []int64{no}
		for level := 1; level <= 3; level++ {
			at := time.Now()
			var next pq.Int64Array
			if err := tx.QueryRowContext(ctx, level_sql, pq.Array(front), pq.Array(seen), 200000).Scan(&next); err != nil {
				t.Fatal(err)
			}
			t.Logf("%s reach level %d: %v, front %d, next %d", name, level, time.Since(at).Round(time.Millisecond), len(front), len(next))
			front, seen = next, append(seen, next...)
		}
	})
	return took
}

func (r *rig) admin(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", r.dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// inRole runs fn in a transaction the way the executor sets one up: in the role of the grade, with its search path and the row scope.
func (r *rig) inRole(t *testing.T, ctx context.Context, tg Target, who kgread.Who, fn func(tx *sql.Tx)) {
	t.Helper()
	adm := r.admin(t)
	tx, err := adm.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var role string
	if err := tx.QueryRowContext(ctx, `SELECT rolname FROM pg_roles WHERE rolname LIKE $1 AND has_schema_privilege(rolname, $2, 'USAGE')`,
		"%\\_"+fmt.Sprint(tg.No)+"\\_"+string(who.Grade), pgschema.QuerySchemaName(tg.No, model.SensitivityOpen, false)).Scan(&role); err != nil {
		t.Fatal(err)
	}
	path := pgschema.SearchPath(tg.No, who.Grade, false)
	if who.Scope != nil {
		path = pgschema.ScopedSearchPath(tg.No, who.Grade, false)
		if _, err := tx.ExecContext(ctx, `SELECT set_config('`+pgschema.RowScopeSetting+`', $1, true)`, who.Scope.Setting()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.ExecContext(ctx, "SET LOCAL ROLE "+pgschema.QuoteIdent(role)+"; SET LOCAL search_path = "+path+"; SET LOCAL work_mem = '64MB'; SET LOCAL max_parallel_workers_per_gather = 0"); err != nil {
		t.Fatal(err)
	}
	fn(tx)
}

// explain runs EXPLAIN (ANALYZE, BUFFERS) of a statement the way the executor runs it.
func (r *rig) explain(t *testing.T, ctx context.Context, tg Target, who kgread.Who, text string, args []any) string {
	t.Helper()
	var b strings.Builder
	r.inRole(t, ctx, tg, who, func(tx *sql.Tx) {
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+text, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			b.WriteString(line + "\n")
		}
	})
	return b.String()
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// padWorld adds copies of the rows of the registry and of the links, k = 1 to copies, that the world does not have yet: the numbers move by k million and the
// refs are new, so a copy is a part of the KG that nothing links to. It makes the tables, their indexes and the statistics as large as those of a KG of many worlds
// while the part that a walk from an object of the world reaches stays as it is. The rows of the types and of the values are not copied: the judgement of a scope
// finds no row there and the object is not one the scope covers, which is the case of an object of another part. (It is the measurement of the cost of a statement
// that does not read what it does not reach, not of a KG of that content.)
func padWorld(t *testing.T, ctx context.Context, db *sql.DB, store string, copies int) {
	t.Helper()
	if copies <= 0 {
		return
	}
	for k := 1; k <= copies; k++ {
		var have int
		if err := db.QueryRowContext(ctx, fmt.Sprintf("SELECT count(*) FROM %s.object WHERE obj_no >= %d AND obj_no < %d", store, k*1000000, (k+1)*1000000)).Scan(&have); err != nil {
			t.Fatal(err)
		}
		if have > 0 {
			continue
		}
		stmts := []string{
			fmt.Sprintf(`INSERT INTO %[1]s.object (obj_no, ref, type_no, name, min_grade, seq_from, retired_seq, first_key)
				SELECT obj_no + %[2]d, 'obj_' || md5(ref || '%[3]d'), type_no, name, min_grade, seq_from, retired_seq, NULL FROM %[1]s.object WHERE obj_no < 1000000`, store, k*1000000, k),
			fmt.Sprintf(`INSERT INTO %[1]s.link (link_no, ref, type_no, src, dst, discriminator, grade, basis, doc, source_refs, content_hash, row_hash, seq_from)
				SELECT link_no + %[2]d, 'lnk_' || md5(ref || '%[3]d'), type_no, src + %[2]d, dst + %[2]d, discriminator, grade, basis, '{}', '[]', content_hash, row_hash, seq_from
				FROM %[1]s.link WHERE link_no < 1000000`, store, k*1000000, k),
		}
		for _, q := range stmts {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := db.ExecContext(ctx, "VACUUM (ANALYZE) "+store+".object, "+store+".link"); err != nil {
		t.Fatal(err)
	}
}
