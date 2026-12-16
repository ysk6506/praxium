package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The fake service the tests of the routes of the runs (ADR-0135) ask, and the harness that puts it behind a server. Every helper and type
// here starts with ir. The runs, the sources, the KG and the words are made up.

const irKG = "kg-63033b0ca389c35a"

var irStart = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// irCalls are the calls the fake got.
type irCalls struct {
	starts  []irStartCall
	cancels []int64
	lists   []ingestsvc.Filter
}

type irStartCall struct {
	KG, Source string
	Accept     []string
}

// irFake is a service of the runs in memory. fail makes a call answer with an error from its skip+1st call on.
type irFake struct {
	mu      sync.Mutex
	runs    map[int64]ingestsvc.Run
	sources []ingestsvc.SourceInfo
	next    int64
	fail    map[string]error
	skip    map[string]int
	n       map[string]int
	irCalls
}

func irNewFake() *irFake {
	return &irFake{runs: map[int64]ingestsvc.Run{}, next: 6, fail: map[string]error{}, skip: map[string]int{}, n: map[string]int{}}
}

// failing makes the calls of the name, after skip of them went through, answer with err.
func (f *irFake) irFailing(call string, skip int, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[call], f.skip[call], f.n[call] = err, skip, 0
}

func (f *irFake) irErr(call string) error {
	f.n[call]++
	if err := f.fail[call]; err != nil && f.n[call] > f.skip[call] {
		return err
	}
	return nil
}

// irReport is a report read from its JSON, so that its lists are empty and not null, as the runner makes it.
func irReport(text string) ingestsvc.Report {
	var r ingestsvc.Report
	if err := json.Unmarshal([]byte(text), &r); err != nil {
		panic(err)
	}
	return r
}

const irEmptyReport = `{"at":"","datasets":[],"problems":[],"other_sources":[],"warnings":[],"diff":{"fingerprint":"000000000000","tally":[]}}`

// irRun is a run in a stage, with a report that is empty.
func irRun(no int64, source, stage string) ingestsvc.Run {
	r := ingestsvc.Run{ID: no, KG: irKG, Source: source, Kind: "full", Trigger: "manual", ApplyMode: "automatic", Stage: stage, StartedAt: irStart,
		UpdatedAt: irStart, Accept: []string{"first_apply"}, Report: irReport(irEmptyReport)}
	if ingestsvc.StageOver(stage) {
		r.EndedAt = irStart.Add(time.Minute)
	}
	return r
}

func (f *irFake) irPut(r ingestsvc.Run) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[r.ID] = r
	f.next = max(f.next, r.ID)
}

func (f *irFake) Start(_ context.Context, kg, source string, accept []string) (ingestsvc.RunID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, irStartCall{KG: kg, Source: source, Accept: accept})
	if err := f.irErr("Start"); err != nil {
		return 0, err
	}
	f.next++
	r := irRun(f.next, source, "receiving")
	r.Accept = append([]string{}, accept...)
	f.runs[f.next] = r
	return f.next, nil
}

func (f *irFake) Get(_ context.Context, no ingestsvc.RunID) (ingestsvc.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.irErr("Get"); err != nil {
		return ingestsvc.Run{}, err
	}
	r, ok := f.runs[no]
	if !ok {
		return ingestsvc.Run{}, kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	return r, nil
}

func (f *irFake) List(_ context.Context, fl ingestsvc.Filter) (ingestsvc.Page, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, fl)
	if err := f.irErr("List"); err != nil {
		return ingestsvc.Page{}, err
	}
	if fl.KG != "" && fl.KG != "main" && fl.KG != irKG {
		return ingestsvc.Page{}, kernel.Errorf(graph.CodeKGNotFound, "no KG %s", fl.KG)
	}
	var all []ingestsvc.Run
	for _, r := range f.runs {
		if (fl.Source == "" || r.Source == fl.Source) && (fl.Before == 0 || r.ID < fl.Before) && irStageIn(fl.Stages, r.Stage) {
			all = append(all, r)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID > all[j].ID })
	limit := fl.Limit
	if limit < 1 || limit > ingestsvc.MaxPage {
		limit = ingestsvc.MaxPage
	}
	page := ingestsvc.Page{Runs: all[:min(limit, len(all))]}
	if len(page.Runs) == limit {
		page.Next = page.Runs[len(page.Runs)-1].ID
	}
	return page, nil
}

func irStageIn(stages []string, stage string) bool {
	if len(stages) == 0 {
		return true
	}
	for _, s := range stages {
		if s == stage {
			return true
		}
	}
	return false
}

func (f *irFake) Cancel(_ context.Context, no ingestsvc.RunID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, no)
	if err := f.irErr("Cancel"); err != nil {
		return err
	}
	r, ok := f.runs[no]
	if !ok {
		return kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	if ingestsvc.StageOver(r.Stage) {
		return kernel.Errorf(ingestsvc.CodeRunStage, "the run %d is over", no)
	}
	r.CancelAskedAt = irStart.Add(2 * time.Second)
	f.runs[no] = r
	return nil
}

func (f *irFake) Sources(context.Context) ([]ingestsvc.SourceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.irErr("Sources"); err != nil {
		return nil, err
	}
	return append([]ingestsvc.SourceInfo{}, f.sources...), nil
}

func (f *irFake) Source(_ context.Context, id string) (ingestsvc.SourceInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.irErr("Source"); err != nil {
		return ingestsvc.SourceInfo{}, err
	}
	for _, s := range f.sources {
		if s.ID == id {
			return s, nil
		}
	}
	return ingestsvc.SourceInfo{}, kernel.Errorf(kernel.CodeNotFound, "no source %s", id)
}

// irSources are two sources by their definitions, the first with a run behind it.
func irSources() []ingestsvc.SourceInfo {
	return []ingestsvc.SourceInfo{
		{ID: "src_inventory", Name: "Inventory", Adapter: "http", Datasets: []ingestsvc.SourceDataset{{ID: "ds_servers", Name: "Servers"}},
			LastRun: &ingestsvc.RunRef{ID: 7, KG: irKG, Stage: "succeeded", StartedAt: irStart, EndedAt: irStart.Add(time.Minute)}},
		{ID: "src_billing", Name: "Billing", Adapter: "postgres", Collector: "ops", Disabled: true, Datasets: []ingestsvc.SourceDataset{}},
	}
}

// irEnv is a server over a service of the runs: the audit lines and the answers it gave are read from it.
type irEnv struct {
	*harness
	v *contract.Validator
}

// irServer puts the service behind a server whose caller holds the roles; a nil service is a server without -source-ingestion.
func irServer(t *testing.T, svc httpapi.IngestService, roles ...access.Role) *irEnv {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	logs := &bytes.Buffer{}
	srv, err := httpapi.New(httpapi.Config{
		Registry: reg, Authenticator: fixedAuthenticator{token: testToken, roles: roles}, Ingest: svc,
		Clock: kernel.NewManualClock(irStart), IDs: kernel.NewSequentialIDs(), Logger: slog.New(slog.NewJSONHandler(logs, nil)), Version: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.MarkStarted()
	return &irEnv{harness: &harness{t: t, server: srv, handler: srv.Handler(), logs: logs}, v: contractValidator(t)}
}

// irPost sends a POST with a body and an Idempotency-Key ("" sends none).
func (e *irEnv) irPost(target, body, key string) reply {
	e.t.Helper()
	headers := []string{"Idempotency-Key", key} // an empty key is sent as an empty header: the call has none
	return e.send(sample{method: http.MethodPost, target: target, body: body}, true, headers...)
}

// irFits fails the test unless the answer is one the contract declares for the operation, with a body that fits its schema.
func (e *irEnv) irFits(method, template string, r reply) {
	e.t.Helper()
	if err := e.v.ValidateResponse(method, template, r.status, r.header.Get("Content-Type"), r.headers, r.body); err != nil {
		e.t.Errorf("%s %s: %v: %s", method, template, err, r.body)
	}
}

// irAudits are the audit lines the server wrote.
func (e *irEnv) irAudits() []map[string]any {
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["audit"] == true && strings.HasPrefix(m["event"].(string), "sync_run") {
			out = append(out, m)
		}
	}
	return out
}

// irData is the data object of an answer.
func irData(t *testing.T, r reply) map[string]any {
	t.Helper()
	data, _ := r.json(t)["data"].(map[string]any)
	if data == nil {
		t.Fatalf("no data in %s", r.body)
	}
	return data
}

// irParams are the params of a problem.
func irParams(t *testing.T, r reply) map[string]any {
	t.Helper()
	params, _ := r.json(t)["params"].(map[string]any)
	return params
}
