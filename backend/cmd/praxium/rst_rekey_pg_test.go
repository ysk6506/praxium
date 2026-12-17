package main

import (
	"context"
	"database/sql"
	"net/http"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"
)

// The move of a KG to the hash key of the installation over REST, on a KG that holds rows with confidential values (ADR-0254 decision 2, REQ-1893). Every call is a
// call of the REST API but one: no route makes a KG of the first generation (a version before the generations is gone), so the test puts the database in the state an
// upgrade leaves, as the test of the command line does (a KG with rows and no row of a generation), before the rows with confidential values are read in.

const rstCasesSource = `{"version":1,"id":"src_cases","adapter":"file","connection":{"files":{"ds_cases":"cases.csv"}},
 "datasets":[{"id":"ds_cases","parser":"csv","natural_key":["case_id"],"columns":[{"name":"case_id"},{"name":"title"},{"name":"amount"},{"name":"currency"}]}]}`

const rstCasesFeed = `{"id":"f_cases","dataset":"ds_cases","object_type":"InvestmentCase","creates_objects":true,"basis":"declared",
 "attributes":[{"attribute":"name","column":"title"},{"attribute":"amount","column":"amount"},{"attribute":"currency","column":"currency"}],
 "identity":[{"scheme":"planning_record_id","column":"case_id","priority":1}]}`

const rstCasesCSV = "case_id,title,amount,currency\nPC-1,Case one,100,EUR\nPC-2,Case two,200,EUR\nPC-3,Case three,300,USD\n"

func rstSQL(t *testing.T, dsn, query string) {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(query); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// rstDefine defines a file source with its mapping and uploads its file.
func rstDefine(t *testing.T, s *irwServer, key, source, mapping, file, dataset, csv string) {
	t.Helper()
	rstOK(t, "define "+key, rstDo(t, s, http.MethodPost, "/v1/source-definitions", "rst-"+key+"-src", source), http.StatusCreated)
	rstOK(t, "map "+key, rstDo(t, s, http.MethodPost, "/v1/mapping-definitions", "rst-"+key+"-map", mapping), http.StatusCreated)
	rstOK(t, "upload "+key, rstUpload(t, s, key, "rst-"+key+"-up", dataset, file, []byte(csv)), http.StatusCreated)
}

// rstReadIn runs a source of the KG to its end and gives the id of the run.
func rstReadIn(t *testing.T, s *irwServer, key, source string) string {
	t.Helper()
	run := rstDo(t, s, http.MethodPost, "/v1/sync-runs", "rst-"+key+"-run", `{"kg":"main","source_id":"`+source+`","accept":["first_apply"]}`)
	rstOK(t, "run "+source, run, http.StatusAccepted)
	id := irwRunID(t, run)
	if end := rstRunEnd(t, s, id); irwAt(end.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run of %s: %s", source, end.text)
	}
	return id
}

// rstCases is the objects of the cases the KG holds, by their ids, with what a read of each answers.
func rstCases(t *testing.T, s *irwServer) map[string]any {
	t.Helper()
	found := rstDo(t, s, http.MethodPost, "/v1/kgs/main/objects:search", "", `{"object_type":"InvestmentCase","shape":"items"}`)
	rstOK(t, "find the cases", found, http.StatusOK)
	out := map[string]any{}
	for _, row := range irwAt(found.doc, "data").([]any) {
		id := row.(map[string]any)["object_id"].(string)
		one := rstDo(t, s, http.MethodGet, "/v1/kgs/main/objects/"+id, "")
		rstOK(t, "read "+id, one, http.StatusOK)
		// the rows are written again with a new change number, so the span of the version is left out: what is compared is what a reader is told of the object
		data, _ := irwAt(one.doc, "data").(map[string]any)
		delete(data, "valid")
		out[id] = data
	}
	return out
}

func rstHashKey(t *testing.T, s *irwServer) (generation, needs any) {
	t.Helper()
	one := rstDo(t, s, http.MethodGet, "/v1/kgs/main", "")
	rstOK(t, "read the KG", one, http.StatusOK)
	return irwAt(one.doc, "data", "hash_key", "generation"), irwAt(one.doc, "data", "hash_key", "needs_rekey")
}

// rstFirstGeneration makes the KG, reads a source that holds no confidential value, puts the KG in the state of the first generation, and reads the three cases in: they
// are hashed with the fixed key. It gives the run that read the cases.
func rstFirstGeneration(t *testing.T, s *irwServer, dsn string) string {
	t.Helper()
	rstOK(t, "make the KG", rstDo(t, s, http.MethodPost, "/v1/kgs", "rst-kg-make", `{"name":"main","role":"production"}`), http.StatusCreated)
	rstDefine(t, s, "src_files", rstSource, impMapping("src_files", impFeed("f_src_files", "ds_servers")), "servers.csv", "ds_servers", rstCSV)
	rstReadIn(t, s, "src_files", "src_files")
	rstSQL(t, dsn, `DELETE FROM kg_hash_key`)
	rstDefine(t, s, "src_cases", rstCasesSource, impMapping("src_cases", rstCasesFeed), "cases.csv", "ds_cases", rstCasesCSV)
	run := rstReadIn(t, s, "src_cases", "src_cases")
	if gen, needs := rstHashKey(t, s); gen != float64(1) || needs != true {
		t.Fatalf("the KG of the first generation says %v, needs a move %v", gen, needs)
	}
	return run
}

// rstSame says that a run of the same file again changes no row and makes no object.
func rstSame(t *testing.T, s *irwServer, run string, want map[string]any) {
	t.Helper()
	again := rstDo(t, s, http.MethodPost, "/v1/sync-runs/"+run+":rerun", "rst-rerun-"+run, `{}`)
	rstOK(t, "the run again", again, http.StatusAccepted)
	id := irwRunID(t, again)
	end := rstRunEnd(t, s, id)
	if irwAt(end.doc, "data", "stage") != "succeeded" || irwAt(end.doc, "data", "report", "diff", "rows") != float64(0) {
		t.Errorf("the run after the move changed rows: %s", end.text)
	}
	if got := rstCases(t, s); !reflect.DeepEqual(got, want) {
		t.Errorf("the objects after the run again:\n%v\nwanted\n%v", got, want)
	}
}

// [REQ-1893]
// A KG of the first generation that holds rows with confidential values is moved over REST: the job is followed to its end and says how many rows it wrote and the version
// it sealed, the KG says it has the new key, a read of every object by the id it had before answers the same, and the same file read again finds each object by its
// identity and changes no row. A second move finds nothing to move.
func TestRstRekeyOfAKGWithConfidentialRowsKeepsEveryObjectAndItsIdentity(t *testing.T) {
	s, dsn := rstServeTuned(t, "-solo-approval", nil)
	run := rstFirstGeneration(t, s, dsn)
	before := rstCases(t, s)
	if len(before) != 3 {
		t.Fatalf("the KG holds %d cases: %v", len(before), before)
	}
	rk := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-rekey-real", `{}`)
	rstOK(t, "the move", rk, http.StatusAccepted)
	job := rstPoll(t, s, "/v1/kgs/main/rekeys/"+irwAt(rk.doc, "data", "id").(string), []string{"succeeded", "failed", "canceled"}, "data", "state")
	if irwAt(job.doc, "data", "state") != "succeeded" || irwAt(job.doc, "data", "result", "already") != false || irwAt(job.doc, "data", "result", "objects") != float64(3) || irwAt(job.doc, "data", "result", "sealed_version") == nil {
		t.Fatalf("the job: %s", job.text)
	}
	if gen, needs := rstHashKey(t, s); gen != float64(2) || needs != false {
		t.Errorf("the KG after the move says %v, needs a move %v", gen, needs)
	}
	if got := rstCases(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("a read by the old id after the move:\n%v\nwanted\n%v", got, before)
	}
	rstSame(t, s, run, before)
	second := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-rekey-again", `{}`)
	rstOK(t, "the move again", second, http.StatusAccepted)
	job = rstPoll(t, s, "/v1/kgs/main/rekeys/"+irwAt(second.doc, "data", "id").(string), []string{"succeeded", "failed", "canceled"}, "data", "state")
	if irwAt(job.doc, "data", "state") != "succeeded" || irwAt(job.doc, "data", "result", "already") != true {
		t.Errorf("the second move: %s", job.text)
	}
	s.irwNone(t)
}

// [REQ-1893]
// A move that is stopped between two chunks leaves a KG that reads the same and says it is to be moved again; asking again writes the rows that are left, and the KG is as after a
// move that was not stopped. (The test cuts the move into chunks of one row and holds it after the first chunk, so that the stop comes between two chunks.)
func TestRstRekeyStoppedBetweenTwoChunksLeavesAKGThatIsTakenUpAgain(t *testing.T) {
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	s, dsn := rstServeTuned(t, "-solo-approval", func(w *wiring) {
		w.rekeyTune = rekeyTune{chunkRows: 1, afterChunk: func(ctx context.Context) {
			once.Do(func() {
				close(held)
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
		}}
	})
	run := rstFirstGeneration(t, s, dsn)
	before := rstCases(t, s)
	rk := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-rekey-cut", `{}`)
	rstOK(t, "the move", rk, http.StatusAccepted)
	id := irwAt(rk.doc, "data", "id").(string)
	select {
	case <-held:
	case <-time.After(60 * time.Second):
		t.Fatalf("the move did not write a chunk: %s", s.errs())
	}
	if now := rstDo(t, s, http.MethodGet, "/v1/kgs/main/rekeys/"+id, ""); irwAt(now.doc, "data", "state") != "running" {
		t.Errorf("the job while it is held: %s", now.text)
	}
	stop := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys/"+id+":cancel", "rst-rekey-cut-cancel", `{}`)
	rstOK(t, "the stop", stop, http.StatusAccepted)
	close(release)
	job := rstPoll(t, s, "/v1/kgs/main/rekeys/"+id, []string{"succeeded", "failed", "canceled"}, "data", "state")
	if irwAt(job.doc, "data", "state") != "canceled" || irwAt(job.doc, "data", "result") != nil {
		t.Fatalf("the job that was stopped: %s", job.text)
	}
	t.Logf("the job that was stopped: %s", job.text)
	if gen, needs := rstHashKey(t, s); gen != float64(2) || needs != true {
		t.Errorf("the KG after the stop says %v, needs a move %v", gen, needs)
	}
	if got := rstCases(t, s); !reflect.DeepEqual(got, before) {
		t.Errorf("a read after the stop:\n%v\nwanted\n%v", got, before)
	}
	rest := rstDo(t, s, http.MethodPost, "/v1/kgs/main/rekeys", "rst-rekey-rest", `{}`)
	rstOK(t, "the move again", rest, http.StatusAccepted)
	job = rstPoll(t, s, "/v1/kgs/main/rekeys/"+irwAt(rest.doc, "data", "id").(string), []string{"succeeded", "failed", "canceled"}, "data", "state")
	if irwAt(job.doc, "data", "state") != "succeeded" || irwAt(job.doc, "data", "result", "already") != false || irwAt(job.doc, "data", "result", "objects") != float64(2) {
		t.Fatalf("the job that took it up again: %s", job.text)
	}
	if gen, needs := rstHashKey(t, s); gen != float64(2) || needs != false {
		t.Errorf("the KG after the rest says %v, needs a move %v", gen, needs)
	}
	rstSame(t, s, run, before)
	keys := make([]string, 0, len(before))
	for k := range before {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) != 3 {
		t.Errorf("the objects: %v", keys)
	}
	s.irwNone(t)
}
