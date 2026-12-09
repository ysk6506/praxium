package savedquery

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/queryexec"
)

const (
	plainSQL = `SELECT serial, name FROM machine WHERE serial = :serial ORDER BY serial`
	cpusSQL  = `SELECT serial, cpus FROM machine WHERE cpus >= :least ORDER BY serial`
	bootSQL  = `SELECT serial, boot FROM machine WHERE serial = :serial`
)

func serialParam() Param {
	return Param{Name: "serial", Type: TypeString, Description: "the serial", Required: true}
}

// [REQ-592] A definition without the fields it needs is refused with the place of each mistake, all of them at once.
func TestADefinitionWithoutItsFieldsIsRefusedWithThePlaceOfEach(t *testing.T) {
	w := newWorld(t)
	_, err := w.create(Doc{})
	for _, want := range []string{"saved_query.field.required@/id", "saved_query.field.required@/title", "saved_query.field.required@/description", "saved_query.field.required@/sql"} {
		if !strings.Contains(problemCodes(err), want) {
			t.Errorf("%s is not told: %s", want, problemCodes(err))
		}
	}
	bad := doc("Bad Id", plainSQL, serialParam())
	bad.Expose = []string{"mcp", "grpc"}
	bad.Params = append(bad.Params, Param{Name: "kg", Type: TypeString}, Param{Name: "serial", Type: "decimal"})
	_, err = w.create(bad)
	for _, want := range []string{"saved_query.field.format@/id", "saved_query.field.value@/expose/1", "saved_query.field.value@/params/1/name", "saved_query.field.duplicate@/params/2/name", "saved_query.field.value@/params/2/type"} {
		if !strings.Contains(problemCodes(err), want) {
			t.Errorf("%s is not told: %s", want, problemCodes(err))
		}
	}
	limits := doc("over", plainSQL, serialParam())
	limits.Limits, limits.Expose = Limits{TimeoutMS: 60000, MaxRows: 5000}, []string{"mcp"}
	if _, err = w.create(limits); !strings.Contains(problemCodes(err), "saved_query.limits.over_executor@/limits/timeout_ms") ||
		!strings.Contains(problemCodes(err), "saved_query.limits.over_executor@/limits/max_rows") {
		t.Errorf("the limits of the executor: %s", problemCodes(err))
	}
}

// [REQ-593] A list of wrong definitions, each refused for its reason and in its place: the values are named and only in the places of values, no
// SELECT *, only a query that reads.
func TestAListOfWrongQueriesIsRefused(t *testing.T) {
	w := newWorld(t)
	p := serialParam()
	for _, c := range []struct {
		name, sql string
		params    []Param
		want      string
	}{
		{"star", `SELECT * FROM machine`, nil, "saved_query.sql.select_star@/sql"},
		{"star-table", `SELECT m.* FROM machine m`, nil, "saved_query.sql.select_star@/sql"},
		{"star-second", `SELECT serial, * FROM machine`, nil, "saved_query.sql.select_star@/sql"},
		{"dollar", `SELECT serial FROM machine WHERE serial = $1`, nil, "saved_query.sql.refused@/sql"},
		{"undeclared", `SELECT serial FROM machine WHERE serial = :other`, nil, "saved_query.param.undeclared@/sql"},
		{"unused", `SELECT serial FROM machine`, []Param{p}, "saved_query.param.unused@/params/0/name"},
		{"write", `DELETE FROM machine WHERE serial = :serial`, []Param{p}, "saved_query.sql.refused@/sql"},
		{"second-statement", `SELECT serial FROM machine; SELECT 1`, nil, "saved_query.sql.refused@/sql"},
		{"table-name", `SELECT serial FROM :serial`, []Param{p}, "saved_query.sql.prepare_failed@/sql"},
		{"type-name", `SELECT CAST(serial AS :serial) FROM machine`, []Param{p}, "saved_query.sql.prepare_failed@/sql"},
		{"no-column", `SELECT nothing FROM machine`, nil, "saved_query.sql.prepare_failed@/sql"},
		{"syntax", `SELECT serial FROM machine WHERE`, nil, "saved_query.sql.prepare_failed@/sql"},
		{"forbidden-function", `SELECT pg_sleep(1) FROM machine`, nil, "saved_query.sql.refused@/sql"},
	} {
		_, err := w.create(doc(c.name, c.sql, c.params...))
		if !strings.Contains(problemCodes(err), c.want) {
			t.Errorf("%s: wanted %s, got %s", c.name, c.want, problemCodes(err))
		}
	}
	// A placeholder in a string, a comment and a cast is no value.
	rec := w.must(doc("not-values", `SELECT serial, ':serial' AS note, serial::text AS again FROM machine /* :serial */ WHERE serial = :serial`, p))
	if len(rec.Columns) != 3 {
		t.Errorf("columns %+v", rec.Columns)
	}
	// The line and the column of a refusal in the text.
	_, err := w.create(doc("where", "SELECT serial\nFROM machine\nWHERE serial = $1"))
	if ie := err.(*InvalidError); ie.Problems[0].Line != 3 || ie.Problems[0].Column != 16 {
		t.Errorf("the place of the refusal: %+v", ie.Problems[0])
	}
}

// [REQ-593] A saved query is prepared at every grade: the columns and their types come from the database, and the lowest grade that can call it
// is written down.
func TestSavingPreparesTheQueryAtEveryGradeAndWritesDownTheColumnsAndTheLowestGrade(t *testing.T) {
	w := newWorld(t)
	open := w.must(doc("plain", plainSQL, serialParam()))
	if open.MinGrade != "open" || open.Status != StatusOK || open.Revision != 1 || open.CheckedKG != "main" {
		t.Errorf("plain: %+v", open)
	}
	if got := fmt.Sprint(open.Columns); got != "[{serial text} {name text}]" {
		t.Errorf("columns of plain: %s", got)
	}
	least := Param{Name: "least", Type: TypeInteger, Default: float64(0)}
	restricted := w.must(doc("cpus", cpusSQL, least))
	if restricted.MinGrade != "restricted" || fmt.Sprint(restricted.Columns) != "[{serial text} {cpus int8}]" {
		t.Errorf("cpus: %s %v", restricted.MinGrade, restricted.Columns)
	}
	if boot := w.must(doc("boot", bootSQL, serialParam())); boot.MinGrade != "confidential" {
		t.Errorf("boot: %s", boot.MinGrade)
	}
	if restricted.Estimate.Cost <= 0 {
		t.Errorf("no estimate was written down: %+v", restricted.Estimate)
	}
	// The same record is what a read gives, and nothing was run on the data: the preparations are audited as the mode describe.
	got, err := w.svc.Get(context.Background(), "cpus")
	if err != nil || got.MinGrade != "restricted" || got.Doc.Params[0].Name != "least" || got.Doc.Engine != EngineSQL {
		t.Errorf("get: %+v %v", got, err)
	}
	var described int
	for _, e := range w.audit.Events() {
		if e.Mode == queryexec.ModeDescribe && e.Path == queryexec.PathSaved {
			described++
		}
		if e.Mode == queryexec.ModeRun {
			t.Errorf("a query ran while saving: %+v", e)
		}
	}
	if described < 3+2+1 {
		t.Errorf("%d preparations", described)
	}
}

// [REQ-592] The id of a saved query is kept: a second one with it is a conflict, a change needs the revision that was read, and an id that makes
// the tool name of another query is refused (REQ-597).
func TestIdsRevisionsAndToolNames(t *testing.T) {
	w := newWorld(t)
	rec := w.must(doc("servers-in-rack", plainSQL, serialParam()))
	if _, err := w.create(doc("servers-in-rack", plainSQL, serialParam())); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("the same id: %v", err)
	}
	if _, err := w.create(doc("servers_in_rack", plainSQL, serialParam())); !strings.Contains(problemCodes(err), "saved_query.id.tool_name_taken@/id") {
		t.Errorf("the same tool name: %s", problemCodes(err))
	}
	next := rec.Doc
	next.Title = "A better title"
	got, err := w.svc.Replace(context.Background(), "servers-in-rack", SaveInput{Doc: next, Actor: "editor-2", IfRevision: 1})
	if err != nil || got.Revision != 2 || got.UpdatedBy != "editor-2" || got.CreatedBy != "editor-1" {
		t.Fatalf("replace: %+v %v", got, err)
	}
	if _, err := w.svc.Replace(context.Background(), "servers-in-rack", SaveInput{Doc: next, Actor: "editor-2", IfRevision: 1}); err == nil {
		t.Error("a replace of a revision that is not the kept one was taken")
	}
	if err := w.svc.Delete(context.Background(), "servers-in-rack", "tester"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Get(context.Background(), "servers-in-rack"); err == nil {
		t.Error("a deleted query is still there")
	}
}

// [REQ-595] A call runs in the role of the grade of the caller: a query that reads a restricted column is an error for a caller of the grade open
// and runs for one of the grade restricted, whoever saved it. The values are the params, with defaults, required, and the list of values.
func TestACallRunsInTheRoleOfTheCallerAndTakesItsParams(t *testing.T) {
	w := newWorld(t)
	w.must(doc("cpus", cpusSQL, Param{Name: "least", Type: TypeInteger, Default: float64(5)}))
	_, err := w.call("cpus", model.SensitivityOpen, nil)
	xe, ok := err.(*queryexec.Error)
	if !ok || xe.Reason != queryexec.ReasonDenied || !strings.Contains(xe.Message, "restricted") {
		t.Fatalf("a caller of the grade open: %v", err)
	}
	res, err := w.call("cpus", model.SensitivityRestricted, nil) // the default 5: SN-B and SN-C
	if err != nil || fmt.Sprint(res.Rows) != "[[SN-B 5] [SN-C 6]]" {
		t.Fatalf("a caller of the grade restricted: %v %v", res, err)
	}
	if res.ChangeSeq != 5 || res.Generation != 1 || fmt.Sprint(res.Columns) != "[serial cpus]" {
		t.Errorf("the answer says %+v", res)
	}
	if res, _ = w.call("cpus", model.SensitivityConfidential, map[string]any{"least": float64(6)}); fmt.Sprint(res.Rows) != "[[SN-C 6]]" {
		t.Errorf("a value of the call: %v", res.Rows)
	}
	last := w.audit.Events()[len(w.audit.Events())-1]
	if last.SavedID != "cpus" || last.Path != queryexec.PathSaved || last.Account != "svc-1" || last.Outcome != queryexec.OutcomeOK || last.SQLHash == "" {
		t.Errorf("the audit: %+v", last)
	}

	w.must(doc("pick", plainSQL, Param{Name: "serial", Type: TypeString, Required: true, Values: []any{"SN-A", "SN-B"}}))
	for _, c := range []struct {
		params map[string]any
		want   string
	}{
		{nil, "saved_query.field.required@/params/serial"},
		{map[string]any{"serial": "SN-C"}, "saved_query.field.value@/params/serial"},
		{map[string]any{"serial": 7}, "saved_query.field.value@/params/serial"},
		{map[string]any{"serial": "SN-A", "other": 1}, "saved_query.field.value@/params/other"},
	} {
		if _, err := w.call("pick", model.SensitivityOpen, c.params); !strings.Contains(problemCodes(err), c.want) {
			t.Errorf("%v: wanted %s, got %s", c.params, c.want, problemCodes(err))
		}
	}
	if res, err = w.call("pick", model.SensitivityOpen, map[string]any{"serial": "SN-B"}); err != nil || len(res.Rows) != 1 {
		t.Errorf("a value of the list: %v %v", res, err)
	}
	if _, err := w.call("nothing", model.SensitivityOpen, nil); err == nil {
		t.Error("a query that is not there ran")
	}
}

// [REQ-595] The limits of the definition keep the answer short.
func TestTheLimitsOfTheDefinitionCutTheAnswer(t *testing.T) {
	w := newWorld(t)
	d := doc("few", `SELECT serial FROM machine ORDER BY serial`)
	d.Limits = Limits{TimeoutMS: 5000, MaxRows: 2}
	w.must(d)
	res, err := w.call("few", model.SensitivityOpen, nil)
	if err != nil || len(res.Rows) != 2 || !res.Truncated {
		t.Errorf("%v %v", res, err)
	}
}

// [REQ-594] The queries are checked again: one that the model no longer fits is marked broken with the reason, answers a call with a fixed
// error, and is mended when the model fits again.
func TestARecheckMarksTheQueriesTheModelBrokeAndMendsThem(t *testing.T) {
	w := newWorld(t)
	w.must(doc("serials", plainSQL, serialParam()))
	w.must(doc("count", `SELECT count(*) AS n FROM machine`))
	rename := func(from, to string) {
		for _, name := range pgschema.QuerySchemaNames(w.rec.KGNo) {
			w.run(fmt.Sprintf(`ALTER VIEW %s.machine RENAME COLUMN %s TO %s`, pgschema.QuoteIdent(name), from, to))
		}
	}
	sum, err := w.svc.Recheck(context.Background(), "system")
	if err != nil || sum.Checked != 2 || len(sum.Broken) != 0 {
		t.Fatalf("a recheck of what works: %+v %v", sum, err)
	}
	rename("serial", "serial_gone") // the property is gone from the model: its column is gone from the views
	sum, err = w.svc.Recheck(context.Background(), "system")
	if err != nil || fmt.Sprint(sum.Broken) != "[serials]" || sum.Checked != 2 {
		t.Fatalf("a recheck after the property went: %+v %v", sum, err)
	}
	rec, _ := w.svc.Get(context.Background(), "serials")
	if rec.Status != StatusBroken || len(rec.Problems) == 0 || rec.Problems[0].Code != CodeSQLPrepare || !strings.Contains(rec.Problems[0].Message, "serial") {
		t.Errorf("the record: %+v", rec)
	}
	_, err = w.call("serials", model.SensitivityOpen, map[string]any{"serial": "x"})
	if be, ok := err.(*BrokenError); !ok || be.ID != "serials" || len(be.Problems) == 0 {
		t.Errorf("a call of a broken query: %v", err)
	}
	if _, err := w.call("count", model.SensitivityOpen, nil); err != nil {
		t.Errorf("a query the model did not break: %v", err)
	}
	rename("serial_gone", "serial")
	sum, _ = w.svc.Recheck(context.Background(), "system")
	if fmt.Sprint(sum.Mended) != "[serials]" || len(sum.Broken) != 0 {
		t.Errorf("a recheck after the property came back: %+v", sum)
	}
	if _, err := w.call("serials", model.SensitivityOpen, map[string]any{"serial": "SN-A"}); err != nil {
		t.Errorf("a mended query: %v", err)
	}
}

// [REQ-594] A recheck that cannot be made, because the KG is not there, says nothing of the queries: they are left as they were.
func TestARecheckWithoutTheKGLeavesTheQueriesAsTheyWere(t *testing.T) {
	w := newWorld(t)
	w.must(doc("count", `SELECT count(*) AS n FROM machine`))
	w.run(`UPDATE saved_query SET checked_kg = 'elsewhere'`)
	sum, err := w.svc.Recheck(context.Background(), "system")
	rec, _ := w.svc.Get(context.Background(), "count")
	if err != nil || sum.Skipped != 1 || rec.Status != StatusOK {
		t.Errorf("%+v %v %s", sum, err, rec.Status)
	}
}

// [REQ-624] A plan is asked for and nothing is run: a query that would take longer than any limit gives its plan at once, and the audit says that
// it was a plan. A plan that is far from the one written down when the query was saved is told as a warning.
func TestAPlanIsGivenAndNothingIsRun(t *testing.T) {
	w := newWorld(t)
	w.must(doc("heavy", `SELECT count(*) AS n FROM generate_series(1, 2000000000) g`))
	clock := kernel.SystemClock{}
	start := clock.Now()
	plan, err := w.svc.Explain(context.Background(), Call{ID: "heavy", Grade: model.SensitivityOpen, Caller: queryexec.Caller{Account: "p"}})
	if err != nil || clock.Now().Sub(start) > 5*time.Second {
		t.Fatalf("%v after %v", err, clock.Now().Sub(start))
	}
	var shape []map[string]any
	if json.Unmarshal(plan.JSON, &shape) != nil || shape[0]["Plan"] == nil {
		t.Errorf("the plan: %s", plan.JSON)
	}
	last := w.audit.Events()[len(w.audit.Events())-1]
	if last.Mode != queryexec.ModeExplain || last.SavedID != "heavy" {
		t.Errorf("the audit: %+v", last)
	}
	adhoc, err := w.svc.ExplainAdHoc(context.Background(), AdHoc{SQL: `SELECT serial FROM machine`, Grade: model.SensitivityOpen,
		Caller: queryexec.Caller{Account: "alice", Human: true, AdHoc: true}})
	if err != nil || !strings.Contains(string(adhoc.JSON), "Plan") {
		t.Errorf("the plan of a free-form query: %s %v", adhoc.JSON, err)
	}
	if _, err := w.svc.ExplainAdHoc(context.Background(), AdHoc{SQL: `SELECT 1`, Grade: model.SensitivityOpen, Caller: queryexec.Caller{Account: "svc"}}); err == nil {
		t.Error("a service account asked for the plan of a free-form query")
	}
	w.must(doc("light", `SELECT serial FROM machine`))
	w.run(`UPDATE saved_query SET estimate = '{"cost": 0.0001, "rows": 1}'::jsonb WHERE query_id = 'light'`)
	if _, err := w.svc.Recheck(context.Background(), "system"); err != nil {
		t.Fatal(err)
	}
	rec, _ := w.svc.Get(context.Background(), "light")
	if rec.Status != StatusOK || len(rec.Problems) != 1 || rec.Problems[0].Code != CodePlanDrift || rec.Problems[0].Severity != SeverityWarning {
		t.Errorf("a plan far from the estimate: %+v", rec.Problems)
	}
}

// [REQ-595] A free-form query is for a person with the ability: the same call by a service account is refused.
func TestAFreeFormQueryIsForAPerson(t *testing.T) {
	w := newWorld(t)
	person := queryexec.Caller{Account: "alice", Human: true, AdHoc: true}
	res, err := w.svc.RunAdHoc(context.Background(), AdHoc{SQL: `SELECT serial FROM machine WHERE serial = $1`, Args: []any{"SN-A"}, Grade: model.SensitivityOpen, Caller: person})
	if err != nil || fmt.Sprint(res.Rows) != "[[SN-A]]" {
		t.Fatalf("%v %v", res, err)
	}
	_, err = w.svc.RunAdHoc(context.Background(), AdHoc{SQL: `SELECT serial FROM machine`, Grade: model.SensitivityOpen, Caller: queryexec.Caller{Account: "svc", AdHoc: true}})
	if xe, ok := err.(*queryexec.Error); !ok || xe.Reason != queryexec.ReasonForbidden {
		t.Errorf("a service account: %v", err)
	}
	if _, err = w.svc.RunAdHoc(context.Background(), AdHoc{KG: "none", SQL: `SELECT 1`, Grade: model.SensitivityOpen, Caller: person}); err == nil {
		t.Error("a KG that is not there")
	}
}
