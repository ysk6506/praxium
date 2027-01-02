package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// The made-up world of the comparison test of ADR-0265: two sources report the same servers under two keys, both with an identifier of one scheme, a third source reports the
// processors and the deployments that stand on a server by its key, and the second source also reports racks. Every helper starts with cvg. Nothing reaches past the loopback.

// cvgRecord is what one source says of one server.
type cvgRecord struct {
	asset, key, ip, rf, host, rack string
}

// cvgData is what the three sources say at one moment. It is the input the oracle builds a KG from.
type cvgData struct {
	a, b []cvgRecord
	// vendor is the maker the third source gives each processor; second is the serial number of the server the processor c-2 stands on.
	vendor map[string]string
	second string
	// socket is the one the processor c-1 sits in: in the one of u-1 the two are one by their key once their servers are merged
	socket string
	// gone are the server records that are not in their source now
	gone map[string]bool
	// late says that the third source also reports the processor u-2 of the server uuid-1, which it does not report at first
	late bool
}

func cvgStart() cvgData {
	return cvgData{
		a: []cvgRecord{
			{asset: "a-1", key: "SN-1", ip: "192.0.2.10", rf: "rf-a1"},
			{asset: "a-2", key: "SN-2", ip: "192.0.2.20", rf: "rf-a2"},
		},
		b: []cvgRecord{
			{asset: "b-1", key: "uuid-1", ip: "192.0.2.10", rf: "rf-b1", host: "h1.example.test", rack: "T1"},
			{asset: "b-2", key: "uuid-2", ip: "192.0.2.20", rf: "rf-b2", host: "h2.example.test", rack: "T2"},
			{asset: "b-3", key: "uuid-3", ip: "192.0.2.10", rf: "rf-b3", host: "h3.example.test", rack: "T1"},
		},
		vendor: map[string]string{"c-1": "Acme", "c-2": "Acme", "u-1": "Acme"},
		second: "SN-1",
		socket: "0",
		gone:   map[string]bool{},
	}
}

const (
	cvgSourceA = `{"version":1,"id":"src_a","adapter":"http","connection":{"base_url":%q,"auth":{"kind":"bearer","credential":{"secret_id":"sec_a"}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"serial_number"},{"name":"manufacturer"},{"name":"ip"},{"name":"rf"}]}]}`
	cvgFeedA = `{"id":"f_src_a","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"retires_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"manufacturer","column":"manufacturer"},{"attribute":"serial_number","column":"serial_number"},{"attribute":"primary_address","column":"ip"}],
	  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial_number"}],"priority":1}],
	  "identifiers":[{"scheme":"redfish_system_id","column":"rf"}]}`
	cvgDatasetsB = `,{"id":"ds_racks","request":{"path":"/racks"},"response_format":"json_lines","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}`
	cvgRackFeed  = `{"id":"f_rack","dataset":"ds_racks","object_type":"Rack","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"tag"}],
	  "identity":[{"components":[{"property":"asset_tag","column":"tag"}],"priority":1}]}`
	cvgLinks = `,"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_src_b","columns":["rack"]},"to":{"feed":"f_rack","columns":["tag"]},"condition":"same_key","basis":"declared"}]}`
)

// cvgSourceC is the definition and the mapping of the third source: images, processors keyed by the server (by the key of src_a or of src_b) and the socket, and deployments.
func cvgSourceC(host string) (string, string) {
	sh := mprShape{u: true, deps: true}
	// every feed retires the objects no record stands under: a feed that does not keeps them, which a KG built from nothing never has (ADR-0265)
	return mprSource(host, sh), strings.ReplaceAll(mprMapping(2, sh), `"creates_objects":true`, `"creates_objects":true,"retires_objects":true`)
}

// cvgUp starts one server with the three sources; its role admin lets the oracle make KGs.
func cvgUp(t *testing.T) *splServer {
	t.Helper()
	a, b, c := splNewAPI(t, srkTok1), splNewAPI(t, srkTok2), splNewAPI(t, srkTok3)
	r := srkNewRig(t)
	feedB := fmt.Sprintf(splFeedB, `,"retires_objects":true,"identifiers":[{"scheme":"redfish_system_id","column":"rf"}]`)
	sourceC, mappingC := cvgSourceC(c.hostPort())
	defs := [][2]string{
		{fmt.Sprintf(cvgSourceA, "http://"+a.hostPort()+"/v1"), impMapping("src_a", cvgFeedA)},
		{fmt.Sprintf(splSourceB, "http://"+b.hostPort()+"/v1", cvgDatasetsB), cvgWithLinks(impMapping("src_b", feedB, cvgRackFeed))},
		{sourceC, mappingC},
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
	return s
}

func cvgWithLinks(mapping string) string { return mapping[:len(mapping)-1] + cvgLinks }

// cvgPublish makes the fake sources answer what the data says.
func (s *splServer) cvgPublish(d cvgData) {
	var a, b []string
	for _, r := range d.records("src_a") {
		a = append(a, fmt.Sprintf(`{"asset_id":%q,"serial_number":%q,"manufacturer":"Acme","ip":%q,"rf":%q}`, r.asset, r.key, r.ip, r.rf))
	}
	for _, r := range d.records("src_b") {
		b = append(b, fmt.Sprintf(`{"asset_id":%q,"uuid":%q,"ip":%q,"host":%q,"rf":%q,"rack":%q}`, r.asset, r.key, r.ip, r.host, r.rf, r.rack))
	}
	s.a.set("/servers", a...)
	s.b.set("/servers", b...)
	s.b.set("/racks", `{"rack_id":"R1","tag":"T1"}`, `{"rack_id":"R2","tag":"T2"}`)
	s.c.set("/images", `{"image_id":"im-1","digest":"sha256:0001"}`)
	cpu := func(id, serial, socket string) string {
		return fmt.Sprintf(`{"cpu_id":%q,"mfr":"Acme","serial":%q,"socket":%q,"vendor":%q}`, id, serial, socket, d.vendor[id])
	}
	s.c.set("/cpus", cpu("c-1", "SN-1", d.socket), cpu("c-2", d.second, "1"))
	parts := []string{`{"cpu_id":"u-1","uuid":"uuid-1","socket":"2"}`}
	if d.late {
		parts = append(parts, `{"cpu_id":"u-2","uuid":"uuid-1","socket":"3"}`)
	}
	s.c.set("/cpus_u", parts...)
	s.c.set("/deps", `{"dep_id":"d-1","digest":"sha256:0001","mfr":"Acme","serial":"SN-1","strat":"rolling"}`)
}

// cvgRun reads a source once into a KG and waits until the run succeeded.
func (s *splServer) cvgRun(t *testing.T, kg, source string) {
	t.Helper()
	a := s.splCall(t, http.MethodPost, "/v1/sync-runs", splKeyOf("run"), `{"kg":"`+kg+`","source_id":"`+source+`","accept":["first_apply","definitions_changed","mass_loss"]}`)
	done := s.splAwait(t, irwRunID(t, a))
	if irwAt(done.doc, "data", "stage") != "succeeded" {
		t.Fatalf("the run of %s into %s did not succeed: %s", source, kg, done.text)
	}
}
