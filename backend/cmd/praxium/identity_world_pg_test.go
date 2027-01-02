package main

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The made-up world of the identity tests of ADR-0266 on PostgreSQL: two sources report servers (any of the three keys of a server: manufacturer and serial number, system
// uuid, BMC MAC) and the racks they stand in, a third reports processors that name their server by its serial number or its uuid. What the sources say is the state of
// idwWorld; reading a source gives the server and the reference model (identity_model_test.go) the same records. Every helper starts with idw. All values are made up.

const (
	idwSourceHead = `{"version":1,"id":%q,"adapter":"http","connection":{"base_url":"http://%s/v1","auth":{"kind":"bearer","credential":{"secret_id":%q}}},"datasets":[%s]}`
	idwServerSet  = `{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},
	  {"name":"serial"},{"name":"uuid"},{"name":"mac"},{"name":"ip"},{"name":"host"},{"name":"mem"},{"name":"rack"}]}`
	idwRackSet = `{"id":"ds_racks","request":{"path":"/racks"},"response_format":"json_lines","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}`
	idwCPUSetS = `{"id":"ds_cpus_s","request":{"path":"/cpus_s"},"response_format":"json_lines","natural_key":["cpu_id"],"columns":[{"name":"cpu_id"},{"name":"mfr"},{"name":"serial"},{"name":"socket"},{"name":"vendor"}]}`
	idwCPUSetU = `{"id":"ds_cpus_u","request":{"path":"/cpus_u"},"response_format":"json_lines","natural_key":["cpu_id"],"columns":[{"name":"cpu_id"},{"name":"uuid"},{"name":"socket"},{"name":"vendor"}]}`
	idwFeed    = `{"id":"f_%s","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"retires_objects":%t,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"manufacturer","column":"mfr"},{"attribute":"serial_number","column":"serial"},
	  {"attribute":"system_uuid","column":"uuid"},{"attribute":"primary_address","column":"ip"},{"attribute":"hostname","column":"host"}%s],
	  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1},
	  {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2},{"scheme":"bmc_mac","column":"mac","priority":3}]}`
	idwRackFeed = `{"id":"f_rack_%s","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"tag"}],"identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]}`
	idwCPUFeed = `{"id":"f_cpu_%s","dataset":"ds_cpus_%s","object_type":"Cpu","creates_objects":true,"retires_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"cpu_id"},{"attribute":"vendor","column":"vendor"}],
	  "identity":[{"components":[{"context":"PART_OF","parent":{"object_type":"PhysicalServer","identity":%s}},{"property":"socket_id","column":"socket"}],"priority":1}]}`
	idwLink = `,"links":[{"id":"l_mounted_%s","link_type":"MOUNTED_IN","from":{"feed":"f_%s","columns":["rack"]},"to":{"feed":"f_rack_%s","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`
)

// idwOptions change the definitions of the world for one case.
type idwOptions struct {
	// keeps says src_a does not retire the objects its records leave
	keeps bool
}

// idwServer is what one source says of one server. An empty key is a key the record does not give; mem is what only src_b says.
type idwServer struct {
	s, u, m, host, rack string
	mem                 int
}

// idwCPU is what src_c says of one processor: by which key it names its server ("S" or "U"), the value of that key, its socket and vendor.
type idwCPU struct {
	by, parent, socket, vendor string
}

type idwWorld struct {
	t *testing.T
	s *splServer
	// servers are by "a/<key>" or "b/<key>"; cpus by their key. A record that is not there is not in its source.
	servers map[string]idwServer
	cpus    map[string]idwCPU
	// read is what each source said when it was last read
	read idwRead
	// model and children are the reference model of the servers and of the processors; opened is when a record was last read new or changed
	model, children *idmModel
	opened          map[string]int
	reads           int
	history         []string
	rd              *cvgReader
}

type idwRead struct {
	servers map[string]idwServer
	cpus    map[string]idwCPU
}

func idwSourceOf(name string) string {
	switch name[0] {
	case 'a':
		return "src_a"
	case 'b':
		return "src_b"
	}
	return "src_c"
}

func idwUp(t *testing.T, opt idwOptions) *idwWorld {
	t.Helper()
	a, b, c := splNewAPI(t, srkTok1), splNewAPI(t, srkTok2), splNewAPI(t, srkTok3)
	r := srkNewRig(t)
	key := func(props ...string) string { return `{"components":[` + strings.Join(props, ",") + `]}` }
	part := func(p, col string) string { return `{"property":"` + p + `","column":"` + col + `"}` }
	// the two server sources each report the racks too: a link names the rack feed of its own mapping, and one tag is one rack
	servers := func(source, short string, retires bool, extra string) string {
		return strings.TrimSuffix(impMapping(source, fmt.Sprintf(idwFeed, source, retires, extra), fmt.Sprintf(idwRackFeed, short)), "}") + fmt.Sprintf(idwLink, short, source, short)
	}
	defs := [][2]string{
		{fmt.Sprintf(idwSourceHead, "src_a", a.hostPort(), "sec_a", idwServerSet+","+idwRackSet), servers("src_a", "a", !opt.keeps, "")},
		{fmt.Sprintf(idwSourceHead, "src_b", b.hostPort(), "sec_b", idwServerSet+","+idwRackSet), servers("src_b", "b", true, `,{"attribute":"total_memory_gib","column":"mem"}`)},
		{fmt.Sprintf(idwSourceHead, "src_c", c.hostPort(), "sec_c", idwCPUSetS+","+idwCPUSetU),
			impMapping("src_c", fmt.Sprintf(idwCPUFeed, "s", "s", key(part("manufacturer", "mfr"), part("serial_number", "serial"))), fmt.Sprintf(idwCPUFeed, "u", "u", key(part("system_uuid", "uuid"))))},
	}
	for _, d := range defs {
		if code, out, errOut := impImport(t, r.e.w, r.e.dataDir, d[0], d[1]); code != exitOK {
			t.Fatalf("import: %d %s%s", code, out, errOut)
		}
	}
	r.srkPutToken("sec_a", "src_a", a.hostPort(), srkTok1)
	r.srkPutToken("sec_b", "src_b", b.hostPort(), srkTok2)
	r.srkPutToken("sec_c", "src_c", c.hostPort(), srkTok3)
	s := splBoot(t, r)
	s.a, s.b, s.c = a, b, c
	w := &idwWorld{t: t, s: s, servers: map[string]idwServer{}, cpus: map[string]idwCPU{}, opened: map[string]int{}, model: idwModel("PhysicalServer"), children: idwModel("Cpu"),
		read: idwRead{servers: map[string]idwServer{}, cpus: map[string]idwCPU{}}, rd: cvgOpen(t, s.dsn)}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("the steps:\n  %s", strings.Join(w.history, "\n  "))
		}
	})
	// A dataset that answers nothing is not a whole read, so every dataset has a record that stays: a server of each server source and a processor of each set of src_c.
	w.servers["a/0"], w.servers["b/0"] = idwServer{s: "SN-0", host: "h-a-0.example.test", rack: "T1"}, idwServer{u: "uuid-0", host: "h-b-0.example.test", rack: "T1"}
	w.cpus["c/0s"], w.cpus["c/0u"] = idwCPU{by: "S", parent: "SN-0", socket: "9", vendor: "Acme"}, idwCPU{by: "U", parent: "uuid-0", socket: "8", vendor: "Acme"}
	for _, source := range []string{"src_b", "src_a", "src_c"} {
		w.run(source)
	}
	return w
}

func (w *idwWorld) note(format string, args ...any) {
	w.history = append(w.history, fmt.Sprintf(format, args...))
}

func idwNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func idwMfr(serial string) string {
	if serial == "" {
		return ""
	}
	return "Acme"
}

// lines are what a source answers for its servers.
func idwServerLines(servers map[string]idwServer, source string) []string {
	var out []string
	for _, name := range idwNames(servers) {
		if idwSourceOf(name) != source {
			continue
		}
		r, mem := servers[name], ""
		if r.mem > 0 {
			mem = fmt.Sprint(r.mem)
		}
		out = append(out, fmt.Sprintf(`{"asset_id":%q,"mfr":%q,"serial":%q,"uuid":%q,"mac":%q,"ip":"192.0.2.10","host":%q,"mem":%q,"rack":%q}`,
			name[2:], idwMfr(r.s), r.s, r.u, r.m, r.host, mem, r.rack))
	}
	return out
}

func idwCPULines(cpus map[string]idwCPU, by string) []string {
	var out []string
	for _, name := range idwNames(cpus) {
		c := cpus[name]
		switch {
		case c.by != by:
		case by == "S":
			out = append(out, fmt.Sprintf(`{"cpu_id":%q,"mfr":"Acme","serial":%q,"socket":%q,"vendor":%q}`, name[2:], c.parent, c.socket, c.vendor))
		default:
			out = append(out, fmt.Sprintf(`{"cpu_id":%q,"uuid":%q,"socket":%q,"vendor":%q}`, name[2:], c.parent, c.socket, c.vendor))
		}
	}
	return out
}

// publish makes the fake sources answer what the world says now.
func (w *idwWorld) publish() {
	w.s.a.set("/servers", idwServerLines(w.servers, "src_a")...)
	w.s.b.set("/servers", idwServerLines(w.servers, "src_b")...)
	racks := []string{`{"rack_id":"R1","tag":"T1"}`, `{"rack_id":"R2","tag":"T2"}`, `{"rack_id":"R3","tag":"T3"}`}
	w.s.a.set("/racks", racks...)
	w.s.b.set("/racks", racks...)
	w.s.c.set("/cpus_s", idwCPULines(w.cpus, "S")...)
	w.s.c.set("/cpus_u", idwCPULines(w.cpus, "U")...)
}

// run reads a source once into the KG main, tells the model what the source says now and gives the answer of the run.
func (w *idwWorld) run(source string) irwAnswer {
	w.t.Helper()
	w.publish()
	done := w.read1("main", source)
	w.reads++
	w.told(source)
	w.computeModel()
	return done
}

// read1 reads a source once, as it is published, into a KG.
func (w *idwWorld) read1(kg, source string) irwAnswer {
	t := w.t
	t.Helper()
	a := w.s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"`+kg+`","source_id":"`+source+`","accept":["first_apply","definitions_changed","mass_loss"]}`)
	done := w.s.splAwait(t, irwRunID(t, a))
	if irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run of %s into %s did not succeed: %s", source, kg, done.text)
	}
	return done
}

// told takes what the source says now as what was read, and notes the records that are new or changed.
func (w *idwWorld) told(source string) {
	if source == "src_c" {
		idwTake(w, source, w.cpus, w.read.cpus)
		return
	}
	idwTake(w, source, w.servers, w.read.servers)
}

func idwTake[V comparable](w *idwWorld, source string, now, read map[string]V) {
	for _, name := range idwNames(read) {
		if _, ok := now[name]; !ok && idwSourceOf(name) == source {
			delete(read, name)
			delete(w.opened, name)
		}
	}
	for name, r := range now {
		if had, ok := read[name]; idwSourceOf(name) == source && (!ok || had != r) {
			w.opened[name], read[name] = w.reads, r
		}
	}
}

// set puts a server record into the world (and nothing else: run reads it).
func (w *idwWorld) set(name string, r idwServer) {
	if r.rack == "" {
		r.rack = "T1"
	}
	if r.host == "" {
		r.host = "h-" + strings.ReplaceAll(name, "/", "-") + ".example.test"
	}
	w.servers[name] = r
	w.note("%s says %+v", name, r)
}

// server puts a server record with the keys written "S1 U1 M1" into the world and reads its source.
func (w *idwWorld) server(name, keys string) {
	w.t.Helper()
	w.set(name, idwKeys(w.servers[name], keys))
	w.run(idwSourceOf(name))
}

// cpu puts a processor record into the world and reads src_c. parent is the key of its server, "S1" or "U1".
func (w *idwWorld) cpu(name, parent, socket string) {
	w.t.Helper()
	c := idwCPU{by: parent[:1], parent: idwValue(parent), socket: socket, vendor: "Acme"}
	w.cpus[name] = c
	w.note("%s says %+v", name, c)
	w.run("src_c")
}

// idwValue is the value of a key written as its scheme and number.
func idwValue(k string) string {
	switch k[0] {
	case 'S':
		return "SN-" + k[1:]
	case 'U':
		return "uuid-" + k[1:]
	}
	return "02000000000" + k[1:] // as the value type of a MAC address writes it
}

// idwKeys gives a record the keys of the text and keeps what else it says.
func idwKeys(r idwServer, keys string) idwServer {
	r.s, r.u, r.m = "", "", ""
	for _, k := range strings.Fields(keys) {
		switch k[0] {
		case 'S':
			r.s = idwValue(k)
		case 'U':
			r.u = idwValue(k)
		default:
			r.m = idwValue(k)
		}
	}
	return r
}

// remove takes records of one source out of it and reads it until they are closed: whole reads in a row did not give them, over a day.
func (w *idwWorld) remove(names ...string) {
	w.t.Helper()
	for _, name := range names {
		delete(w.servers, name)
		delete(w.cpus, name)
		w.note("%s is gone", name)
	}
	source := idwSourceOf(names[0])
	w.publish()
	w.s.cvgRun(w.t, "main", source)
	if _, err := w.s.clock.Advance(ingest.UnseenSpan); err != nil {
		w.t.Fatal(err)
	}
	for i := 1; i < ingest.UnseenRuns-1; i++ {
		w.s.cvgRun(w.t, "main", source)
	}
	w.run(source)
}
