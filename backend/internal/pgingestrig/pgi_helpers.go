package pgingestrig

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"iter"
	"strings"
	"time"
)

const PgiSourceJSON = `{"id":"src_pgi","name":"pgi","adapter":"file","datasets":[
 {"id":"ds_places","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"site"},{"name":"building"},{"name":"floor"},{"name":"room"},{"name":"rack"},{"name":"tag"}]},
 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"rack_tag"},{"name":"power_state"}]},
 {"id":"ds_vms","parser":"json_lines","natural_key":["uuid"],"columns":[{"name":"uuid"},{"name":"name"}]}
]}`

const PgiMappingJSON = `{"feeds":[
 {"id":"f_rack","dataset":"ds_places","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Room","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Floor","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Building","identity":{"components":[{"context":"LOCATED_IN","parent":{"object_type":"Site","identity":{"components":[{"property":"site_code","column":"site"}]}}},{"property":"name","column":"building"}]}}},{"property":"name","column":"floor"}]}}},{"property":"name","column":"room"}]}}},{"property":"name","column":"rack"}],"priority":1},
   {"components":[{"property":"asset_tag","column":"tag"}],"priority":2}]},
 {"id":"f_server","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"serial_number","column":"serial"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_vm","dataset":"ds_vms","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"name"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}
],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_server","columns":["rack_tag"]},"to":{"feed":"f_rack","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`

const PgiPlaces = "row_id,site,building,floor,room,rack,tag\n1,HQ,B1,F1,R1,rack a,RK1\n2,HQ,B1,F1,R1,rack b,RK2\n3,HQ,B1,F2,R2,rack c,RK3\n"

const PgiServers = "asset_id,serial,manufacturer,rack_tag,power_state\nSV1,sn1,Zorvane,RK1,on\nSV2,sn2,Zorvane,RK2,off\n"

const PgiVMs = "{\"uuid\":\"u-1\",\"name\":\"vm one\"}\n{\"uuid\":\"u-2\",\"name\":\"vm two\"}\n"

// pgiTexts is a reader of the datasets of a source from texts; a dataset it has no text of is not given.
type PgiTexts map[string]string

func (m PgiTexts) ReadPages(ctx context.Context, _ string, ds ingest.Dataset, opts ingest.PageOptions) iter.Seq2[ingest.Page, error] {
	return func(yield func(ingest.Page, error) bool) {
		text, ok := m[ds.ID]
		if !ok {
			yield(ingest.Page{}, kernel.Errorf(kernel.CodeNotFound, "not given"))
			return
		}
		for p, err := range ingest.StreamPages(ctx, strings.NewReader(text), ds, opts) {
			if !yield(p, err) {
				return
			}
		}
	}
}

func (m PgiTexts) Check(ctx context.Context, source string, ds ingest.Dataset) ingest.CheckResult {
	return ingest.CheckFirstPage(ctx, m, source, ds)
}

func PgiAll() PgiTexts {
	return PgiTexts{"ds_places": PgiPlaces, "ds_servers": PgiServers, "ds_vms": PgiVMs}
}

func PgiPlan(t TB, source, mapping string) *ingest.Plan {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseSource(strings.NewReader(source))
	if err != nil {
		t.Fatal(err)
	}
	m, err := ingest.ParseMapping(strings.NewReader(mapping))
	if err != nil {
		t.Fatal(err)
	}
	plan, err := ingest.CompileScale(reg, src, m)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func PgiDatasets(plan *ingest.Plan) []string {
	var out []string
	for _, d := range plan.Source.Datasets {
		out = append(out, d.ID)
	}
	return out
}

// pgiEnv is a test server with a store of KGs, a connection pool and the Store of this unit.
type PgiEnv struct {
	Ctx   context.Context
	Pst   *pgstore.Store
	Pool  *pgconn.Pool
	St    *pgingest.Store
	Admin *sql.DB
}

// pgiOpen opens the stores on a new database the migrations ran on (a copy of a template, ADR-0120).
func PgiOpen(t TB) *PgiEnv {
	t.Helper()
	PgiParallel(t)
	return PgiOpenOn(t, pgconn.NewMigratedTestDatabase(t))
}

// pgiSerial are the tests that run alone, after the others of this unit (ADR-0120): the ones that hold what the planner reads to
// bounds, whose plans come from the statistics ANALYZE and the autovacuum make, and the one that measures the lock table every
// connection of the server shares.
var PgiSerial = map[string]bool{
	"TestExpWhatManyRecordsOfARunShareIsReadOnceForAUnitSoTheRowsReadGoWithTheNumberOfRecords":               true,
	"TestIdnEveryStatementOfAUnitReadsTheRegistryByItsIndexesAndWhatItReadsOfItDoesNotGrowWithTheSource":     true,
	"TestIdnWhenEveryRecordIsInTheSamePlaceAUnitReadsOfTheRegistryWhatItDidWhenTheyWereInManyAndNoMore":      true,
	"TestIdnMeasureTheIdentificationOfARunWithAChangeOfOneInTen":                                             true,
	"TestIdnAGroupOfSeveralObjectsIsReadOnceForEachKeyAndWhatAUnitReadsOfItGrowsWithTheGroupAndNoFaster":     true,
	"TestIdnMeasureTheIdentificationOfAGroupOfManyObjects":                                                   true,
	"TestRcpWhatManyRecordsOfAnObjectShareIsReadOnceSoTheRowsReadGoWithTheNumberOfLines":                     true,
	"TestRdfABucketReadsTheIndexRangeItCoversAndNotTheWholeTableAndWhatItReadsDoesNotGrowWithTheSource":      true,
	"TestPgiPuttingASourceToAKGAndTakingItOffHoldFewLocksAndDeletingAKGOfManySourcesFitsTheDefaultLockTable": true,
	"TestTplTheDatabaseATestOfTheReceivingStartsFromIsTheOneOpenCreateKGAndAttachSourceMakeTheSlowWay":       true,
	// ADR-0121 (#113): the plan the planner chooses with the statistics the run gives it, and what the statements read in that plan
	"TestIdnTheQuestionsOfARoundAreReadByTheirIndexWithTheStatisticsTheRunGivesThePlanner":            true,
	"TestExpWhatTheStatementsReadInThePlanTheServerChoosesGoesWithTheRecordsAndNotWithTheRestOfTheKG": true,
}

// pgiParallel lets the test run beside the other tests of this unit, each on its own database, unless it is one of pgiSerial.
func PgiParallel(t TB) {
	if !PgiSerial[t.Name()] {
		pgconn.TestInParallel(t)
	}
}

// pgiOpenOn opens the stores on a test database the test has made.
func PgiOpenOn(t TB, dsn string) *PgiEnv {
	t.Helper()
	ctx := context.Background()
	models, err := pgstore.TestOnlyModelsWithoutQuerySchema()
	if err != nil {
		t.Fatal(err)
	}
	pst, err := pgstore.Open(ctx, pgstore.Config{DSN: dsn, Models: models})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pst.Close() })
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	admin, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return &PgiEnv{Ctx: ctx, Pst: pst, Pool: pool, St: pgingest.New(pool), Admin: admin}
}

// kg makes a KG of the standard model.
func (e *PgiEnv) Kg(t TB, n int) graph.KG {
	t.Helper()
	kg, err := e.Pst.CreateKG(e.Ctx, PgiKG(t, n))
	if err != nil {
		t.Fatal(err)
	}
	return kg
}

// pgiKG is the n-th KG of the standard model the tests make, as CreateKG is given it.
func PgiKG(t TB, n int) graph.KG {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	id, err := kernel.ParseID[graph.KGKind](fmt.Sprintf("kg-%016x", n))
	if err != nil {
		t.Fatal(err)
	}
	return graph.KG{ID: id, Name: fmt.Sprintf("pgi%d", n), Role: graph.RoleTest, DefinitionSetHash: reg.Hash(), CreatedAt: time.Unix(1000, 0)}
}

// attach puts the source of a plan to the KG.
func (e *PgiEnv) Attach(t TB, kg graph.KG, plan *ingest.Plan) pgingest.SourceRef {
	t.Helper()
	ref, err := e.St.AttachSource(e.Ctx, kg.ID, plan.Source.ID, PgiDatasets(plan))
	if err != nil {
		t.Fatal(err)
	}
	return ref
}

func (e *PgiEnv) Open(t TB, kg graph.KG, source, owner string) ingest.RunLease {
	t.Helper()
	l, err := e.St.OpenRun(e.Ctx, ingest.RunOpen{KG: kg.ID, Source: source, Owner: owner, Term: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func (e *PgiEnv) Count(t TB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.Admin.QueryRowContext(e.Ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (e *PgiEnv) Text(t TB, query string, args ...any) string {
	t.Helper()
	var s sql.NullString
	if err := e.Admin.QueryRowContext(e.Ctx, query, args...).Scan(&s); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return s.String
}

func (e *PgiEnv) Exec(t TB, query string, args ...any) {
	t.Helper()
	if _, err := e.Admin.ExecContext(e.Ctx, query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// table is the name of a table of the source's partition in the KG, quoted, for a query of the test.
func PgiTable(ref pgingest.SourceRef, table string) string {
	return fmt.Sprintf(`"s_%d"."%s_p%d"`, ref.KGNo, table, ref.SrcNo)
}

func PgiCodeIs(err error, code kernel.Code) bool { return err != nil && kernel.CodeOf(err) == code }

// pgiExpireLease makes the lease of a run run out, as the passing of time does.
func (e *PgiEnv) Expire(t TB, run int64) {
	t.Helper()
	e.Exec(t, `UPDATE sync_run SET lease_until = now() - interval '1 second' WHERE run_no = $1`, run)
}
