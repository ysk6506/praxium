package pgingestrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"strings"
	"testing"
)

// grdAlone is rdfNew for a test that runs alone.
func grdAlone(t *testing.T, plan *ingest.Plan) *pgingestrig.RdfSetup {
	t.Helper()
	datasets := pgingestrig.PgiDatasets(plan)
	then := func(dsn string) error {
		pool, err := pgconn.Open(context.Background(), pgconn.Config{DSN: dsn})
		if err != nil {
			return err
		}
		_, err = pgingest.New(pool).AttachSource(context.Background(), pgingestrig.PgiKG(t, 1).ID, plan.Source.ID, datasets)
		if cerr := pool.Close(); err == nil {
			err = cerr
		}
		return err
	}
	dsn, kg := pgstore.NewTestDatabaseWithKG(t, true, pgingestrig.PgiKG(t, 1), "pgingest AttachSource "+plan.Source.ID+" "+strings.Join(datasets, ","), then)
	e := pgingestrig.PgiOpenOn(t, dsn)
	return &pgingestrig.RdfSetup{E: e, Kg: kg, Plan: plan, Ref: pgingestrig.RdfRefOf(t, e, kg, plan.Source.ID)}
}

// grdReads keeps, for every statement of the names watched, the rows each relation gave to the most read unit and how many units there were.
// indexed asks for the plan a table of millions of rows gets (no scan of a whole table, no hash or merge join), as the tests of the
// identification do: the tables of a test are small enough for a scan of the whole to cost less.
type grdReads struct {
	watch   map[string]bool
	indexed bool
	most    map[string]map[string]float64
	units   map[string]int
}

func grdReadsOf(names ...string) *grdReads {
	r := &grdReads{watch: map[string]bool{}, most: map[string]map[string]float64{}, units: map[string]int{}}
	for _, n := range names {
		r.watch[n] = true
	}
	return r
}

// grdExplain is a hook that asks the server how it runs a statement watched, in the plan it chooses, and undoes what that did.
func (r *grdReads) grdExplain(tx *sql.Tx, what, query string, args []any) {
	if !r.watch[what] {
		return
	}
	if _, err := tx.Exec("SAVEPOINT grd_plan"); err != nil {
		panic(err)
	}
	defer func() {
		if _, err := tx.Exec("ROLLBACK TO SAVEPOINT grd_plan"); err != nil {
			panic(err)
		}
	}()
	for _, set := range []string{"SET LOCAL enable_hashjoin = off", "SET LOCAL enable_mergejoin = off", "SET LOCAL enable_seqscan = off"} {
		if !r.indexed {
			break
		}
		if _, err := tx.Exec(set); err != nil {
			panic(err)
		}
	}
	var doc []byte
	if err := tx.QueryRow("EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, FORMAT JSON) "+query, args...).Scan(&doc); err != nil {
		panic(fmt.Sprintf("%s: %v", what, err))
	}
	var top []struct{ Plan map[string]any }
	if err := json.Unmarshal(doc, &top); err != nil {
		panic(err)
	}
	rows := map[string]float64{}
	var walk func(map[string]any)
	walk = func(node map[string]any) {
		if name, ok := node["Relation Name"].(string); ok {
			actual, _ := node["Actual Rows"].(float64)
			loops, _ := node["Actual Loops"].(float64)
			removed, _ := node["Rows Removed by Filter"].(float64)
			rows[name] += (actual + removed) * loops
		}
		kids, _ := node["Plans"].([]any)
		for _, k := range kids {
			if m, ok := k.(map[string]any); ok {
				walk(m)
			}
		}
	}
	for _, p := range top {
		walk(p.Plan)
	}
	r.units[what]++
	if r.most[what] == nil {
		r.most[what] = map[string]float64{}
	}
	for name, n := range rows {
		r.most[what][name] = max(r.most[what][name], n)
	}
}

// grdOf is the rows the relations whose names start with the prefix gave to the most read unit of the statement.
func (r *grdReads) grdOf(what, prefix string) float64 {
	n := 0.0
	for name, rows := range r.most[what] {
		if strings.HasPrefix(name, prefix) {
			n += rows
		}
	}
	return n
}

// [REQ-993]
func TestGrdTheObjectsAliveAreCountedForTheTypesAskedAndEachReadsNoMoreThanItsBound(t *testing.T) {
	s := grdAlone(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	rack, _ := reg.ObjectTypeByName("Rack")
	server, _ := reg.ObjectTypeByName("PhysicalServer")
	// a big table of racks and one of servers, made in the database
	for i, ty := range []model.ObjectType{rack, server} {
		s.E.Exec(t, fmt.Sprintf(`INSERT INTO "s_%d".t_%d (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
			SELECT %d000000 + g, 'r' || g, 'n' || g, 0, '{}', '\x00', '\x00', 1 FROM generate_series(1, 3000) g`, s.Ref.KGNo, ty.TypeNo, i+1))
	}
	s.E.Exec(t, fmt.Sprintf(`ANALYZE "s_%d".t_%d`, s.Ref.KGNo, rack.TypeNo))
	reads := grdReadsOf("count the objects alive")
	s.E.St.LiveSeen = reads.grdExplain
	got, err := s.E.St.LiveObjects(s.E.Ctx, s.Kg.ID, map[int]int{rack.TypeNo: 61})
	if err != nil || len(got) != 1 || got[rack.TypeNo] != 61 {
		t.Fatalf("the racks alive up to 61: %v %v", got, err)
	}
	table := fmt.Sprintf("t_%d", rack.TypeNo)
	if n := reads.grdOf("count the objects alive", table); n > 61 || len(reads.most["count the objects alive"]) != 1 || reads.units["count the objects alive"] != 1 {
		t.Errorf("the count of the racks read %v rows: %v", n, reads.most)
	}
	got, err = s.E.St.LiveObjects(s.E.Ctx, s.Kg.ID, map[int]int{rack.TypeNo: 5000, server.TypeNo: 11})
	if err != nil || got[rack.TypeNo] != 3000 || got[server.TypeNo] != 11 || reads.units["count the objects alive"] != 3 {
		t.Errorf("the racks and the servers alive: %v %v", got, err)
	}
	s.E.St.LiveSeen = nil
	if _, err := s.E.St.LiveObjects(s.E.Ctx, s.Kg.ID, map[int]int{rack.TypeNo: -1}); err == nil {
		t.Error("a bound below zero was counted to")
	}
	other, err := kernel.ParseID[graph.KGKind]("kg-00000000000000ee")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.E.St.LiveObjects(s.E.Ctx, other, map[int]int{rack.TypeNo: 1}); err == nil {
		t.Error("the objects of a KG that is not there were counted")
	}
	if _, err := s.E.St.LiveObjects(s.E.Ctx, s.Kg.ID, map[int]int{32000: 1}); err == nil {
		t.Error("the objects of a type that has no table were counted")
	}
}

// grdBig is a flow of the server for the texts whose pages, chunks and intervals hold a source of hundreds of records at a time.
func grdBig(v *pgingestrig.FlwServer, texts pgingestrig.PgiTexts) *ingest.Flow {
	f := pgingestrig.FlwFlowOf(v, texts)
	f.Pages = ingest.PageOptions{MaxRows: 1000}
	f.Sizes.ChunkRows, f.Sizes.VolatileLimit = 2000, 2000
	return f
}

// grdSeedAll keeps n racks as raw records of the source (made in the database, as a run before would leave them) and runs it with no rack
// shown (none of them is a record of the run by the comparison, which only counts their absence) and its KG marked to be computed whole, and
// gives what the units of the seed of everything read.
func grdSeedAll(t *testing.T, n, size int) *grdReads {
	t.Helper()
	s := grdAlone(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	s.E.Exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate)
		SELECT $1, $2, 'R' || g, '\x00', ARRAY['R' || g, 'T' || g], 0, 1, 0 FROM generate_series(1, %d) g`, pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord), n), s.Ref.SrcNo, s.RdfNo("ds_rk"))
	s.E.Exec(t, fmt.Sprintf(`ANALYZE %s`, pgingestrig.PgiTable(s.Ref, pgschema.TableRawRecord)))
	v := pgingestrig.FlwServerOf(s, t, "server-a", nil)
	v.Sizes.IdentifyRows = size
	v.Clock.Set(pgingestrig.GrdAt(0))
	reads := grdReadsOf("seed all end", "add every open record")
	reads.indexed = true
	s.E.St.IdentSeen = reads.grdExplain
	l := pgingestrig.FlwOpen(v, t)
	res, err := grdBig(v, grdRacks(0)).Run(s.E.Ctx, l, nil)
	s.E.St.IdentSeen = nil
	if err != nil || res.End.Stage != ingest.RunSucceeded || pgingestrig.GrdCounts(s, t, l.No, "identify,full") != "true" {
		t.Fatalf("the run of %d racks came out as %+v: %v", n, res, err)
	}
	if got := pgingestrig.GrdCounts(s, t, l.No, "identify,counts,everything"); got != fmt.Sprint(n) {
		t.Fatalf("the seed of everything of %d racks added %s", n, got)
	}
	return reads
}

// [REQ-995]
func TestGrdAUnitOfTheSeedOfEverythingReadsItsRangeOfTheRawRecordsSoTheSeedGoesWithTheRecordsAndNotWithTheirSquare(t *testing.T) {
	const m, size = 100, 25
	small, large := grdSeedAll(t, m, size), grdSeedAll(t, 3*m, size)
	for _, c := range []struct {
		reads *grdReads
		n     int
	}{{small, m}, {large, 3 * m}} {
		// a unit for every size records (the last finds no end after it): the units go with the records
		if got := c.reads.units["seed all end"]; got != c.n/size {
			t.Errorf("%d records: %d units", c.n, got)
		}
		end, add := c.reads.grdOf("seed all end", "raw_record"), c.reads.grdOf("add every open record", "raw_record")
		if end > size+1 || add > size+1 {
			t.Errorf("%d records: a unit read %v raw records to find its end and %v to add them, more than a unit of %d", c.n, end, add, size)
		}
	}
	if s, l := small.grdOf("add every open record", "raw_record"), large.grdOf("add every open record", "raw_record"); l > s {
		t.Errorf("a unit read %v raw records of a source three times as big, and %v of the smaller", l, s)
	}
}
