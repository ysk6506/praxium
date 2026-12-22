package main

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The GPU flow of the standard model, from the request for capacity to the hours used, made by ingestion only (ADR-0243, ADR-0262): a CSV source gives the
// requests, the investment cases, the allotments, the orders, the servers and GPUs that arrived, the project and the service that are open and the limits (a
// limit is keyed by the scheduler and by what it applies to), and a source over HTTP gives the jobs, their allocations and the usage summaries (a summary is
// keyed by what it applies to). Nothing is written to the database but by a run. The data is made up. Every helper starts with gpf.

const gpfPlanSource = `{"version":1,"id":"src_plan","adapter":"file","connection":{"files":{"ds_project":"project.csv","ds_service":"service.csv","ds_sched":"sched.csv",
 "ds_demand":"demand.csv","ds_case":"case.csv","ds_allot":"allot.csv","ds_order":"order.csv","ds_server":"server.csv","ds_gpu":"gpu.csv","ds_limit_p":"limit_p.csv","ds_limit_s":"limit_s.csv"}},
 "datasets":[
 {"id":"ds_project","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]},
 {"id":"ds_service","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]},
 {"id":"ds_sched","parser":"csv","natural_key":["sid"],"columns":[{"name":"sid"},{"name":"fam"},{"name":"cluster"}]},
 {"id":"ds_demand","parser":"csv","natural_key":["demand_id"],"columns":[{"name":"demand_id"},{"name":"case_id"},{"name":"purpose"},{"name":"kind"},{"name":"qty"},{"name":"state"}]},
 {"id":"ds_case","parser":"csv","natural_key":["case_id"],"columns":[{"name":"case_id"},{"name":"review"}]},
 {"id":"ds_allot","parser":"csv","natural_key":["allot_id"],"columns":[{"name":"allot_id"},{"name":"case_id"},{"name":"kind"},{"name":"qty"},{"name":"state"},{"name":"project"},{"name":"service"}]},
 {"id":"ds_order","parser":"csv","natural_key":["po_id"],"columns":[{"name":"po_id"},{"name":"allot_id"},{"name":"ordered"},{"name":"received"},{"name":"state"}]},
 {"id":"ds_server","parser":"csv","natural_key":["asset"],"columns":[{"name":"asset"},{"name":"mfr"},{"name":"serial"},{"name":"po_id"}]},
 {"id":"ds_gpu","parser":"csv","natural_key":["serial"],"columns":[{"name":"serial"},{"name":"mfr"},{"name":"server_mfr"},{"name":"server_serial"}]},
 {"id":"ds_limit_p","parser":"csv","natural_key":["limit_id"],"columns":[{"name":"limit_id"},{"name":"fam"},{"name":"cluster"},{"name":"project"},{"name":"kind"},{"name":"resource"},{"name":"amount"},{"name":"allot_id"}]},
 {"id":"ds_limit_s","parser":"csv","natural_key":["limit_id"],"columns":[{"name":"limit_id"},{"name":"fam"},{"name":"cluster"},{"name":"service"},{"name":"kind"},{"name":"resource"},{"name":"amount"},{"name":"allot_id"}]}]}`

const gpfSchedSource = `{"version":1,"id":"src_sched","adapter":"http","push":{"enabled":true},"connection":{"base_url":%q,"requests_per_second":200,"auth":{"kind":"none"}},
 "datasets":[
 {"id":"ds_job","request":{"path":"/jobs"},"response_format":"json_lines","natural_key":["job_number"],"columns":[{"name":"job_number"},{"name":"fam"},{"name":"cluster"},{"name":"submitted"},{"name":"purpose"},{"name":"gpus"}]},
 {"id":"ds_alloc","request":{"path":"/allocations"},"response_format":"json_lines","natural_key":["alloc_id"],"columns":[{"name":"alloc_id"},{"name":"fam"},{"name":"cluster"},{"name":"job_number"},{"name":"submitted"},{"name":"resource_set"},{"name":"resource"},{"name":"amount"}]},
 {"id":"ds_use_p","request":{"path":"/usage_project"},"response_format":"json_lines","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"project"},{"name":"period"},{"name":"purpose"},{"name":"resource"},{"name":"hours"}]},
 {"id":"ds_use_s","request":{"path":"/usage_service"},"response_format":"json_lines","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"service"},{"name":"period"},{"name":"purpose"},{"name":"resource"},{"name":"hours"}]}]}`

// gpfAttrs writes the attributes of a feed from pairs of the attribute and its column.
func gpfAttrs(pairs ...string) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, fmt.Sprintf(`{"attribute":%q,"column":%q}`, pairs[i], pairs[i+1]))
	}
	return "[" + strings.Join(out, ",") + "]"
}

// gpfFeed is a feed that makes objects of a type, with the key given.
func gpfFeed(id, ds, typ, attrs, key string) string {
	return `{"id":"` + id + `","dataset":"` + ds + `","object_type":"` + typ + `","creates_objects":true,"basis":"declared","attributes":` + attrs + `,"identity":[` + key + `]}`
}

func gpfScheme(scheme, col string) string {
	return `{"scheme":"` + scheme + `","column":"` + col + `"}`
}

func gpfProp(p, col string) string { return `{"property":"` + p + `","column":"` + col + `"}` }

func gpfKey(comps ...string) string { return `{"components":[` + strings.Join(comps, ",") + `]}` }

func gpfCtx(link, parent, key string) string {
	return `{"context":"` + link + `","parent":{"object_type":"` + parent + `","identity":` + key + `}}`
}

// gpfLink is a link of the columns of one feed (a comma between the names, when there are more than one) to the columns of another.
func gpfLink(id, link, from, fromCols, to, toCols string) string {
	cols := func(c string) string { return `["` + strings.ReplaceAll(c, ",", `","`) + `"]` }
	return `{"id":"` + id + `","link_type":"` + link + `","from":{"feed":"` + from + `","columns":` + cols(fromCols) + `},"to":{"feed":"` + to + `","columns":` + cols(toCols) + `},"condition":"same_key","basis":"declared"}`
}

// The keys of the scheduler, of the job under it, and of what a limit or a summary applies to.
var (
	gpfSchedKey   = gpfKey(gpfProp("scheduler_family", "fam"), gpfProp("cluster_name", "cluster"))
	gpfJobKey     = gpfKey(gpfCtx("MANAGED_BY", "Scheduler", gpfSchedKey), gpfProp("job_number", "job_number"), gpfProp("submitted_at", "submitted"))
	gpfAllocKey   = gpfKey(gpfCtx("PART_OF", "Job", gpfJobKey), gpfProp("resource_set", "resource_set"))
	gpfProjectKey = func(col string) string { return gpfKey(gpfProp("project_code", col)) }
	gpfServiceKey = func(col string) string { return gpfKey(gpfProp("service_code", col)) }
)

// gpfPlanMapping reads the CSV source. A limit has two contexts: the scheduler that manages it and the project or the service it applies to.
func gpfPlanMapping() string {
	limit := func(id, ds, target, targetType, targetKey string) string {
		return gpfFeed(id, ds, "UsageLimit", gpfAttrs("name", "limit_id", "limit_kind", "kind", "resource_kind", "resource", "amount", "amount"),
			gpfKey(gpfCtx("MANAGED_BY", "Scheduler", gpfSchedKey), gpfCtx("APPLIES_TO", targetType, targetKey), gpfProp("limit_kind", "kind")))
	}
	feeds := []string{
		gpfFeed("f_project", "ds_project", "Project", gpfAttrs("name", "code", "project_code", "code"), gpfProjectKey("code")),
		gpfFeed("f_service", "ds_service", "ApplicationService", gpfAttrs("name", "code", "service_code", "code"), gpfServiceKey("code")),
		gpfFeed("f_sched", "ds_sched", "Scheduler", gpfAttrs("name", "sid", "scheduler_family", "fam", "cluster_name", "cluster"), gpfSchedKey),
		gpfFeed("f_demand", "ds_demand", "DemandRequest", gpfAttrs("name", "demand_id", "purpose", "purpose", "resource_kind", "kind", "quantity", "qty", "state", "state"), gpfScheme("planning_record_id", "demand_id")),
		gpfFeed("f_case", "ds_case", "InvestmentCase", gpfAttrs("name", "case_id", "review_state", "review"), gpfScheme("planning_record_id", "case_id")),
		gpfFeed("f_allot", "ds_allot", "CapacityAllotment", gpfAttrs("name", "allot_id", "resource_kind", "kind", "quantity", "qty", "state", "state"), gpfScheme("planning_record_id", "allot_id")),
		gpfFeed("f_order", "ds_order", "PurchaseOrder", gpfAttrs("name", "po_id", "quantity_ordered", "ordered", "quantity_received", "received", "state", "state"), gpfScheme("planning_record_id", "po_id")),
		gpfFeed("f_server", "ds_server", "PhysicalServer", gpfAttrs("name", "asset", "manufacturer", "mfr", "serial_number", "serial"), gpfKey(gpfProp("manufacturer", "mfr"), gpfProp("serial_number", "serial"))),
		gpfFeed("f_gpu", "ds_gpu", "Accelerator", gpfAttrs("name", "serial", "manufacturer", "mfr", "serial_number", "serial"), gpfKey(gpfProp("manufacturer", "mfr"), gpfProp("serial_number", "serial"))),
		limit("f_limit_p", "ds_limit_p", "project", "Project", gpfProjectKey("project")),
		limit("f_limit_s", "ds_limit_s", "service", "ApplicationService", gpfServiceKey("service")),
	}
	links := []string{
		gpfLink("l_cover", "COVERED_BY", "f_demand", "case_id", "f_case", "case_id"),
		gpfLink("l_fund", "FUNDED_BY", "f_allot", "case_id", "f_case", "case_id"),
		gpfLink("l_order", "FULFILLS", "f_order", "allot_id", "f_allot", "allot_id"),
		gpfLink("l_part", "PART_OF", "f_gpu", "server_mfr,server_serial", "f_server", "mfr,serial"),
		gpfLink("l_arrive", "FULFILLS", "f_server", "po_id", "f_order", "po_id"),
		gpfLink("l_apply_p", "APPLIES_TO", "f_allot", "project", "f_project", "code"),
		gpfLink("l_apply_s", "APPLIES_TO", "f_allot", "service", "f_service", "code"),
		gpfLink("l_enforce_p", "ENFORCES", "f_limit_p", "allot_id", "f_allot", "allot_id"),
		gpfLink("l_enforce_s", "ENFORCES", "f_limit_s", "allot_id", "f_allot", "allot_id"),
	}
	return `{"version":1,"id":"src_plan","feeds":[` + strings.Join(feeds, ",") + `],"links":[` + strings.Join(links, ",") + `]}`
}

// gpfSchedMapping reads the HTTP source: a job is keyed by its scheduler, an allocation by its job, a summary by the project or the service it applies to.
func gpfSchedMapping() string {
	summary := func(id, ds, targetType, targetKey string) string {
		return gpfFeed(id, ds, "UsageSummary", gpfAttrs("name", "row_id", "period_start", "period", "resource_kind", "resource", "workload_purpose", "purpose", "amount_used", "hours"),
			gpfKey(gpfCtx("APPLIES_TO", targetType, targetKey), gpfProp("period_start", "period"), gpfProp("resource_kind", "resource"), gpfProp("workload_purpose", "purpose")))
	}
	feeds := []string{
		gpfFeed("f_job", "ds_job", "Job", gpfAttrs("name", "job_number", "job_number", "job_number", "submitted_at", "submitted", "workload_purpose", "purpose", "gpu_count", "gpus"), gpfJobKey),
		gpfFeed("f_alloc", "ds_alloc", "Allocation", gpfAttrs("name", "alloc_id", "resource_set", "resource_set", "resource_kind", "resource", "amount", "amount"), gpfAllocKey),
		summary("f_use_p", "ds_use_p", "Project", gpfProjectKey("project")),
		summary("f_use_s", "ds_use_s", "ApplicationService", gpfServiceKey("service")),
	}
	return `{"version":1,"id":"src_sched","feeds":[` + strings.Join(feeds, ",") + `]}`
}

// gpfFiles are the files of the CSV source: the rows of each dataset after its header.
var gpfFiles = map[string]string{
	"ds_project": "code\nproj-alpha\n",
	"ds_service": "code\nsvc-beta\n",
	"ds_sched":   "sid,fam,cluster\nsched-1,hpc_batch,c1\n",
	"ds_demand":  "demand_id,case_id,purpose,kind,qty,state\nD-1,C-1,training,gpu,4,approved\nD-2,C-2,inference,gpu,2,approved\n",
	"ds_case":    "case_id,review\nC-1,approved\nC-2,approved\n",
	"ds_allot": "allot_id,case_id,kind,qty,state,project,service\nA-1,C-1,gpu,4,active,proj-alpha,\n" +
		"A-2,C-2,gpu,2,confirmed,,svc-beta\n",
	"ds_order":  "po_id,allot_id,ordered,received,state\nPO-1,A-1,4,4,received\nPO-2,A-2,2,1,partially_received\n",
	"ds_server": "asset,mfr,serial,po_id\nsrv-1,Acme,SN-100,PO-1\nsrv-2,Acme,SN-200,PO-2\n",
	"ds_gpu": "serial,mfr,server_mfr,server_serial\nG-1,Acme,Acme,SN-100\nG-2,Acme,Acme,SN-100\nG-3,Acme,Acme,SN-100\nG-4,Acme,Acme,SN-100\n" +
		"G-5,Acme,Acme,SN-200\n",
	"ds_limit_p": "limit_id,fam,cluster,project,kind,resource,amount,allot_id\nL-1,hpc_batch,c1,proj-alpha,quota,gpu,8,A-1\nL-3,hpc_batch,c1,proj-alpha,max_runtime,other,24,A-1\n",
	"ds_limit_s": "limit_id,fam,cluster,service,kind,resource,amount,allot_id\nL-2,hpc_batch,c1,svc-beta,quota,gpu,4,A-2\n",
}

var gpfFileNames = map[string]string{"ds_project": "project.csv", "ds_service": "service.csv", "ds_sched": "sched.csv", "ds_demand": "demand.csv", "ds_case": "case.csv",
	"ds_allot": "allot.csv", "ds_order": "order.csv", "ds_server": "server.csv", "ds_gpu": "gpu.csv", "ds_limit_p": "limit_p.csv", "ds_limit_s": "limit_s.csv"}

// gpfServer is a production server with its first administrator, the people of the test (each with a token) and the fake API the second source reads.
type gpfServer struct {
	*athServer
	api   *gpfAPI
	root  string
	ops   string
	other string
}

// gpfAPI is the fake HTTP API of the second source: it answers the lines a path was given, as JSON lines.
type gpfAPI struct {
	srv   *httptest.Server
	mu    sync.Mutex
	lines map[string]string
}

func gpfNewAPI(t *testing.T) *gpfAPI {
	t.Helper()
	a := &gpfAPI{lines: map[string]string{}}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		body, ok := a.lines[r.URL.Path]
		a.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// set gives the lines a path answers from the next read on.
func (a *gpfAPI) set(path string, lines ...string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines[path] = strings.Join(lines, "\n") + "\n"
}

// gpfStart defines the two sources over REST (as proposals that two approvers merge) and starts the server with the queries on.
func gpfStart(t *testing.T) *gpfServer {
	t.Helper()
	api := gpfNewAPI(t)
	r := srkNewRig(t)
	if err := os.MkdirAll(r.e.dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := dsnFile(t, pgstore.NewTestDatabase(t))
	root := wfbBootstrapPG(t, path)
	s := athServeTuned(t, []string{"-store", "postgres", "-store-dsn-file", path, "-store-data-dir", r.e.dataDir}, nil, nil,
		func(d *wiring) {
			d.open = systemOpen
			d.callLimits = httpapi.Limits{PerSecond: -1} // as irwServeWith: the clock stands still and the waits of the test ask over and over
		}, "-source-ingestion", "-secrets-key-file", r.keyFile, "-source-inbox", t.TempDir(), "-instance-name", "gpf-0",
		"-solo-approval", "-definitions-poll", "0", "-queries", "-queries-harden")
	ep := s.endpoint
	editor := wfbUser(t, ep, root, "ed", "editor", "operator")
	boss := wfbUser(t, ep, root, "boss", "admin", "approver")
	peer := wfbUser(t, ep, root, "peer", "approver")
	sched := fmt.Sprintf(gpfSchedSource, "http://127.0.0.1:"+strconv.Itoa(api.srv.Listener.Addr().(*net.TCPAddr).Port)+"/v1")
	for _, d := range []struct{ path, body string }{
		{"/v1/source-definitions", gpfPlanSource}, {"/v1/mapping-definitions", gpfPlanMapping()},
		{"/v1/source-definitions", sched}, {"/v1/mapping-definitions", gpfSchedMapping()},
	} {
		wfbDefine(t, ep, d.path, d.body, editor, boss, peer)
	}
	return &gpfServer{athServer: s, api: api, root: root, ops: wfbUser(t, ep, root, "ops", "operator", "editor")}
}

// gpfUpload puts the files of the CSV source in, as the person who operates the sources.
func (s *gpfServer) gpfUpload(t *testing.T, files map[string]string) {
	t.Helper()
	for ds, name := range gpfFileNames {
		text, ok := files[ds]
		if !ok {
			continue
		}
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		_ = w.WriteField("dataset", ds)
		part, _ := w.CreateFormFile("file", name)
		_, _ = part.Write([]byte(text))
		_ = w.Close()
		req, err := http.NewRequest(http.MethodPost, s.endpoint+"/v1/sources/src_plan/uploads", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+s.ops)
		req.Header.Set("Content-Type", w.FormDataContentType())
		req.Header.Set("Idempotency-Key", fmt.Sprintf("gpf-up-%s-%d", ds, gpfKeys.Add(1)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("upload %s: %d %s", ds, resp.StatusCode, raw)
		}
	}
}

var gpfKeys atomic.Int64

// gpfRun reads a source and waits for the run to end well.
func (s *gpfServer) gpfRun(t *testing.T, source string) {
	t.Helper()
	started := wfbCall(t, s.endpoint, http.MethodPost, "/v1/sync-runs", s.ops, `{"kg":"main","source_id":"`+source+`","accept":["first_apply","definitions_changed"]}`)
	wfbWant(t, "start the run of "+source, started, http.StatusAccepted)
	id, _ := started.at("data", "id").(string)
	wfbWaitRun(t, s.endpoint, s.ops, id)
	done := wfbCall(t, s.endpoint, http.MethodGet, "/v1/sync-runs/"+id, s.ops, "")
	if problems, _ := done.at("data", "report", "problems").([]any); len(problems) > 0 {
		t.Errorf("the run of %s has problems: %v", source, problems)
	}
	if n := done.at("data", "report", "identify", "unresolved"); n != 0.0 {
		t.Errorf("the run of %s left %v records unresolved", source, n)
	}
}

// gpfPush sends the events of a dataset of the HTTP source, as the service account that feeds the source.
func (s *gpfServer) gpfPush(t *testing.T, dataset, events string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.endpoint+"/v1/sources/src_sched/datasets/"+dataset+"/change-events", strings.NewReader(events))
	if err != nil {
		t.Fatal(err)
	}
	wfbWant(t, "make the account", wfbCall(t, s.endpoint, http.MethodPost, "/v1/system-accounts", s.root, `{"name":"feed","roles":["ingester"]}`), http.StatusCreated)
	issued := wfbCall(t, s.endpoint, http.MethodPost, "/v1/tokens", s.root, `{"owner":"feed","roles":["ingester"],"expires_in_days":30}`)
	wfbWant(t, "the token of the account", issued, http.StatusCreated)
	req.Header.Set("Authorization", "Bearer "+issued.at("data", "token").(string))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("push to %s: %d %s", dataset, resp.StatusCode, raw)
	}
}

// gpfQuery runs a free-form query as the person with the token and gives its rows as text, one line per row with the cells joined by a bar, and the names of the columns.
func (s *gpfServer) gpfQuery(t *testing.T, token, sql string) (rows []string, columns []string) {
	t.Helper()
	a := wfbCall(t, s.endpoint, http.MethodPost, "/v1/kgs/main/queries:run", token, fmt.Sprintf(`{"sql":%q}`, sql))
	wfbWant(t, sql, a, http.StatusOK)
	data, _ := a.at("data").([]any)
	for _, r := range data {
		var cells []string
		for _, c := range r.([]any) {
			cells = append(cells, fmt.Sprint(c))
		}
		rows = append(rows, strings.Join(cells, "|"))
	}
	cols, _ := a.at("meta", "columns").([]any)
	for _, c := range cols {
		columns = append(columns, c.(map[string]any)["name"].(string))
	}
	return rows, columns
}

func gpfWant(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n%s\nwant:\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// gpfSnake is the name of a type as the views write it: PurchaseOrder is purchase_order.
func gpfSnake(name string) string {
	var out []rune
	for i, r := range name {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				out = append(out, '_')
			}
			r += 'a' - 'A'
		}
		out = append(out, r)
	}
	return string(out)
}

// gpfLinks are the links of the flow, as the type of the link and the names of its two ends. A limit has the two links of its contexts (the scheduler and what it applies
// to), a summary has one, and the links no context makes come from the link definitions.
var gpfLinks = []string{
	"applies_to A-1 > proj-alpha", "applies_to A-2 > svc-beta", "applies_to L-1 > proj-alpha", "applies_to L-2 > svc-beta", "applies_to L-3 > proj-alpha",
	"applies_to U-1 > proj-alpha", "applies_to U-2 > proj-alpha", "applies_to U-3 > proj-alpha", "applies_to U-4 > svc-beta",
	"covered_by D-1 > C-1", "covered_by D-2 > C-2", "enforces L-1 > A-1", "enforces L-2 > A-2", "enforces L-3 > A-1",
	"fulfills PO-1 > A-1", "fulfills PO-2 > A-2", "fulfills srv-1 > PO-1", "fulfills srv-2 > PO-2", "funded_by A-1 > C-1", "funded_by A-2 > C-2",
	"managed_by 1001 > sched-1", "managed_by L-1 > sched-1", "managed_by L-2 > sched-1", "managed_by L-3 > sched-1", "part_of AL-1 > 1001",
	"part_of G-1 > srv-1", "part_of G-2 > srv-1", "part_of G-3 > srv-1", "part_of G-4 > srv-1", "part_of G-5 > srv-2",
}

// [REQ-1984] [REQ-1985] [REQ-1986]
// The whole GPU flow is made by ingestion only (ADR-0262): the request, the investment case, the allotment, the order, the server and the GPUs that arrived, the project
// and the service that open, the job, its allocation, the limits that enforce the allotments and the usage summaries, each with its links. Then allotment_status says what
// was ordered, received and installed and the limit, a caller who reads open values has no column of the hours used and one who reads restricted values has it, and the
// same sources read again change nothing.
func TestGpfTheWholeGpuFlowIsMadeByIngestionOnly(t *testing.T) {
	s := gpfStart(t)
	ep := s.endpoint
	s.api.set("/v1/jobs", `{"job_number":"1001","fam":"hpc_batch","cluster":"c1","submitted":"2026-01-02T10:00:00Z","purpose":"training","gpus":"4"}`)
	s.api.set("/v1/allocations", `{"alloc_id":"AL-1","fam":"hpc_batch","cluster":"c1","job_number":"1001","submitted":"2026-01-02T10:00:00Z","resource_set":"node-01:gpu0-3","resource":"gpu","amount":"4"}`)
	s.api.set("/v1/usage_project",
		`{"row_id":"U-1","project":"proj-alpha","period":"2026-01-01","purpose":"training","resource":"gpu_hour","hours":"10"}`,
		`{"row_id":"U-2","project":"proj-alpha","period":"2026-02-01","purpose":"training","resource":"gpu_hour","hours":"5.5"}`,
		`{"row_id":"U-3","project":"proj-alpha","period":"2026-01-01","purpose":"training","resource":"cpu_core_hour","hours":"100"}`)
	s.api.set("/v1/usage_service", `{"row_id":"U-4","service":"svc-beta","period":"2026-01-01","purpose":"inference","resource":"gpu_hour","hours":"7"}`)

	// the planning, the arrival and the limits first, then what the scheduler says
	s.gpfUpload(t, gpfFiles)
	s.gpfRun(t, "src_plan")
	s.gpfRun(t, "src_sched")

	read := func() {
		t.Helper()
		counts := map[string]string{"DemandRequest": "2", "InvestmentCase": "2", "CapacityAllotment": "2", "PurchaseOrder": "2", "PhysicalServer": "2", "Accelerator": "5",
			"Project": "1", "ApplicationService": "1", "Scheduler": "1", "Job": "1", "Allocation": "1", "UsageLimit": "3", "UsageSummary": "4"}
		for typ, n := range counts {
			if got, _ := s.gpfQuery(t, s.root, "SELECT count(*) FROM object WHERE type = '"+gpfSnake(typ)+"'"); len(got) != 1 || got[0] != n {
				t.Errorf("%s objects: %v, want %s", typ, got, n)
			}
		}
		links, _ := s.gpfQuery(t, s.root, `SELECT l.type || ' ' || a.name || ' > ' || b.name FROM link l JOIN object a ON a.id = l.src JOIN object b ON b.id = l.dst ORDER BY 1`)
		gpfWant(t, "links", links, gpfLinks...)
	}
	read()

	// the people who read: one with no grant reads the open values, one with a grant of restricted reads the restricted ones too
	reader := wfbUser(t, ep, s.root, "restricted-reader", "operator")
	wfbWant(t, "the grant", wfbCall(t, ep, http.MethodPost, "/v1/grants", s.root,
		`{"subject_id":"restricted-reader","role":"operator","scope":{"kgs":["main"]},"max_grade":"restricted","reason":"reads the hours used"}`), http.StatusCreated)
	openReader := wfbUser(t, ep, s.root, "open-reader", "operator")
	const status = "SELECT * FROM allotment_status ORDER BY name"
	rows, cols := s.gpfQuery(t, openReader, status)
	if strings.Join(cols, ",") != "id,name,resource_kind,allotted,ordered,received,installed_gpus,limit_total,status" {
		t.Errorf("the columns the open grade reads: %v", cols)
	}
	if len(rows) != 2 || !strings.Contains(rows[0], "|A-1|gpu|4|4|4|4|8|ready") || !strings.Contains(rows[1], "|A-2|gpu|2|2|1|1|4|awaiting_receipt") {
		t.Errorf("allotment_status of the open grade: %v", rows)
	}
	rows, cols = s.gpfQuery(t, reader, status)
	if strings.Join(cols, ",") != "id,name,resource_kind,allotted,ordered,received,installed_gpus,limit_total,used_gpu_hours,status" {
		t.Errorf("the columns the restricted grade reads: %v", cols)
	}
	if len(rows) != 2 || !strings.Contains(rows[0], "|A-1|gpu|4|4|4|4|8|15.5|ready") || !strings.Contains(rows[1], "|A-2|gpu|2|2|1|1|4|7|awaiting_receipt") {
		t.Errorf("allotment_status of the restricted grade: %v", rows)
	}

	// the same capture again changes nothing
	s.gpfRun(t, "src_plan")
	s.gpfRun(t, "src_sched")
	read()

	// a trial of the source with a candidate mapping reads the same rows into a place of its own and leaves the KG as it is (ADR-0262)
	item := `{"kind":"mapping","name":"src_sched","body":` + gpfSchedMapping() + `}`
	trial := wfbCall(t, ep, http.MethodPost, "/v1/trial-ingests", s.ops, `{"kg":"main","source_id":"src_sched","candidate":{"items":[`+item+`]}}`)
	wfbWant(t, "start the trial", trial, http.StatusAccepted)
	id, _ := trial.at("data", "id").(string)
	var stage any
	for i := 0; i < 200 && stage != "succeeded" && stage != "failed" && stage != "canceled"; i++ {
		time.Sleep(100 * time.Millisecond)
		stage = wfbCall(t, ep, http.MethodGet, "/v1/trial-ingests/"+id, s.ops, "").at("data", "stage")
	}
	if stage != "succeeded" {
		t.Errorf("the trial ended at %v", stage)
	}
	read()

	// a summary that comes as an event (the stream) is keyed by what it applies to as a row of a file is: it adds to the hours the allotment has used
	s.gpfPush(t, "ds_use_p", `[{"event_id":"ev-0001","record":{"row_id":"U-5","project":"proj-alpha","period":"2026-03-01","purpose":"training","resource":"gpu_hour","hours":"2.5"}}]`)
	var hours []string
	for i := 0; i < 60 && (len(hours) != 1 || !strings.HasSuffix(hours[0], "|18")); i++ {
		time.Sleep(300 * time.Millisecond)
		if clock, ok := s.d.clock.(*kernel.ManualClock); ok { // the clock of the tests stands still: the server applies what the stream gave it after seconds that only this moves on
			_, _ = clock.Advance(time.Second)
		}
		hours, _ = s.gpfQuery(t, reader, "SELECT name, used_gpu_hours FROM allotment_status WHERE name = 'A-1'")
	}
	gpfWant(t, "the hours used after the event", hours, "A-1|18")
	if got, _ := s.gpfQuery(t, s.root, "SELECT l.type || ' ' || a.name || ' > ' || b.name FROM link l JOIN object a ON a.id = l.src JOIN object b ON b.id = l.dst WHERE a.name = 'U-5'"); len(got) != 1 || got[0] != "applies_to U-5 > proj-alpha" {
		t.Errorf("the links of the summary the event made: %v", got)
	}
}
