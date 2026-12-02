package pgingest

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The links the contexts of the keys declare (ADR-0138). Every helper, type and constant the tests add starts with ctl, so that none meets
// a name of another test file of this folder; they declare no method.

// ctlSource is the datasets of the tests: the sites, the places of a site (a building, a floor and a room on a row, as a file of places
// gives them: a building is on as many rows as it has rooms), the racks with the room they are in and their tag, tenants under tenants,
// servers and chassis, the fans of each, and control planes with the clusters their two keys say.
const ctlSource = `{"id":"src_ctl","name":"ctl","adapter":"file","datasets":[
 {"id":"ds_sites","parser":"csv","natural_key":["code"],"columns":[{"name":"code"}]},
 {"id":"ds_places","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"site"},{"name":"building"},{"name":"floor"},{"name":"room"}]},
 {"id":"ds_racks","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"site"},{"name":"building"},{"name":"floor"},{"name":"room"},{"name":"name"},{"name":"tag"}]},
 {"id":"ds_tenants","parser":"csv","natural_key":["tid"],"columns":[{"name":"tid"},{"name":"parent"},{"name":"name"}]},
 {"id":"ds_servers","parser":"csv","natural_key":["asset"],"columns":[{"name":"asset"},{"name":"mfr"},{"name":"serial"}]},
 {"id":"ds_chassis","parser":"csv","natural_key":["asset"],"columns":[{"name":"asset"},{"name":"mfr"},{"name":"serial"}]},
 {"id":"ds_sfans","parser":"csv","natural_key":["fan_id"],"columns":[{"name":"fan_id"},{"name":"mfr"},{"name":"serial"},{"name":"slot"}]},
 {"id":"ds_cfans","parser":"csv","natural_key":["fan_id"],"columns":[{"name":"fan_id"},{"name":"mfr"},{"name":"serial"},{"name":"slot"}]},
 {"id":"ds_planes","parser":"csv","natural_key":["plane_id"],"columns":[{"name":"plane_id"},{"name":"c1"},{"name":"c2"},{"name":"name"}]},
 {"id":"ds_clusters","parser":"csv","natural_key":["uid"],"columns":[{"name":"uid"}]}]}`

// ctlKey and ctlCtx write an identity key of components and a context component whose parent has a key.
func ctlKey(comps ...string) string { return `{"components":[` + strings.Join(comps, ",") + `]}` }

func ctlCtx(link, parent, key string) string {
	return `{"context":"` + link + `","parent":{"object_type":"` + parent + `","identity":` + key + `}}`
}

func ctlProp(p, col string) string { return `{"property":"` + p + `","column":"` + col + `"}` }

// The keys of the places, each with the parents above it (a rack is four levels down).
var (
	ctlSiteKey     = ctlKey(ctlProp("site_code", "site"))
	ctlBuildingKey = ctlKey(ctlCtx("LOCATED_IN", "Site", ctlSiteKey), ctlProp("name", "building"))
	ctlFloorKey    = ctlKey(ctlCtx("LOCATED_IN", "Building", ctlBuildingKey), ctlProp("name", "floor"))
	ctlRoomKey     = ctlKey(ctlCtx("LOCATED_IN", "Floor", ctlFloorKey), ctlProp("name", "room"))
	ctlBoxKey      = ctlKey(ctlProp("manufacturer", "mfr"), ctlProp("serial_number", "serial"))
)

// ctlFeed is a feed that makes and retires objects of a type, named by a column, with the keys given.
func ctlFeed(id, ds, typ, name string, keys ...string) string {
	return `{"id":"` + id + `","dataset":"` + ds + `","object_type":"` + typ + `","creates_objects":true,"retires_objects":true,"basis":"declared",` +
		`"attributes":[{"attribute":"name","column":"` + name + `"}],"identity":[` + strings.Join(keys, ",") + `]}`
}

// ctlMapping is the mapping of ctlSource: every key that has a context declares the link to the nearest parent.
var ctlMapping = `{"feeds":[` + strings.Join([]string{
	ctlFeed("f_site", "ds_sites", "Site", "code", ctlKey(ctlProp("site_code", "code"))),
	ctlFeed("f_building", "ds_places", "Building", "building", ctlBuildingKey),
	ctlFeed("f_floor", "ds_places", "Floor", "floor", ctlFloorKey),
	ctlFeed("f_room", "ds_places", "Room", "room", ctlRoomKey),
	ctlFeed("f_rack", "ds_racks", "Rack", "name", `{"components":[`+ctlCtx("LOCATED_IN", "Room", ctlRoomKey)+`,`+ctlProp("name", "name")+`],"priority":1}`,
		`{"components":[`+ctlProp("asset_tag", "tag")+`],"priority":2}`),
	ctlFeed("f_tenant", "ds_tenants", "Tenant", "name", `{"scheme":"tenant_id","column":"tid","priority":1}`,
		`{"components":[`+ctlCtx("PART_OF", "Tenant", `{"scheme":"tenant_id","column":"parent"}`)+`,`+ctlProp("name", "name")+`],"priority":2}`),
	ctlFeed("f_server", "ds_servers", "PhysicalServer", "asset", ctlBoxKey),
	ctlFeed("f_chassis", "ds_chassis", "Chassis", "asset", ctlBoxKey),
	ctlFeed("f_sfan", "ds_sfans", "Fan", "slot", ctlKey(ctlCtx("PART_OF", "PhysicalServer", ctlBoxKey), ctlProp("slot_name", "slot"))),
	ctlFeed("f_cfan", "ds_cfans", "Fan", "slot", ctlKey(ctlCtx("PART_OF", "Chassis", ctlBoxKey), ctlProp("slot_name", "slot"))),
	ctlFeed("f_cluster", "ds_clusters", "ContainerCluster", "uid", `{"scheme":"k8s_cluster_uid","column":"uid"}`),
	ctlFeed("f_plane", "ds_planes", "ControlPlane", "name",
		`{"components":[`+ctlCtx("PART_OF", "ContainerCluster", `{"scheme":"k8s_cluster_uid","column":"c1"}`)+`,`+ctlProp("name", "name")+`],"priority":1}`,
		`{"components":[`+ctlCtx("PART_OF", "ContainerCluster", `{"scheme":"k8s_cluster_uid","column":"c2"}`)+`],"priority":2}`),
}, ",") + `]}`

// ctlHeaders is the header line of each dataset.
var ctlHeaders = map[string]string{"ds_sites": "code", "ds_places": "row_id,site,building,floor,room", "ds_racks": "rack_id,site,building,floor,room,name,tag",
	"ds_tenants": "tid,parent,name", "ds_servers": "asset,mfr,serial", "ds_chassis": "asset,mfr,serial", "ds_sfans": "fan_id,mfr,serial,slot",
	"ds_cfans": "fan_id,mfr,serial,slot", "ds_planes": "plane_id,c1,c2,name", "ds_clusters": "uid"}

// ctlCapture is the rows of every dataset (without the header line).
type ctlCapture map[string][]string

// ctlFirst is the rows of the first capture: rack a and rack b are in R1, rack c in R2; rack d has a tag and no room; rack e is in a
// room no row has, and has a tag; rack f is in that room and has no tag. A server and a chassis share a maker and a serial number: their
// fans in slot fan1 are two fans. The first control plane's two keys say one cluster, the second's say two.
func ctlFirst() ctlCapture {
	return ctlCapture{
		"ds_sites":  {"HQ"},
		"ds_places": {"1,HQ,B1,F1,R1", "2,HQ,B1,F1,R1b", "3,HQ,B1,F2,R2"},
		"ds_racks": {"K1,HQ,B1,F1,R1,rack a,T1", "K2,HQ,B1,F1,R1,rack b,T2", "K3,HQ,B1,F2,R2,rack c,T3", "K4,,,,,rack d,T4", "K5,HQ,B1,F9,R9,rack e,T5",
			"K6,HQ,B1,F9,R9,rack f,"},
		"ds_tenants": {"t1,,root", "t2,t1,child", "t3,t2,grandchild"},
		"ds_servers": {"S1,Zorvane,sn1"}, "ds_chassis": {"C1,Zorvane,sn1"},
		"ds_sfans": {"FA,Zorvane,sn1,fan1", "FC,Zorvane,sn1,fan2"}, "ds_cfans": {"FB,Zorvane,sn1,fan1"},
		"ds_clusters": {"c-one", "c-two"}, "ds_planes": {"P1,c-one,c-one,cp one", "P2,c-one,c-two,cp two"},
	}
}

// ctlWith is the capture with the rows of a dataset replaced.
func ctlWith(c ctlCapture, ds string, rows ...string) ctlCapture {
	out := ctlCapture{}
	for k, v := range c {
		out[k] = v
	}
	out[ds] = rows
	return out
}

// ctlFiles is the files of the capture.
func ctlFiles(c ctlCapture) pgiTexts {
	out := pgiTexts{}
	for ds, rows := range c {
		out[ds] = ctlHeaders[ds] + "\n" + strings.Join(append(append([]string{}, rows...), ""), "\n")
	}
	return out
}

// ctlLinks is the links the KG has open, each as its type, its two ends (type and name) and, when basis, its basis and source references.
func ctlLinks(s *rdfSetup, t *testing.T, basis bool) []string {
	t.Helper()
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	snap, err := s.e.pst.Snapshot(s.e.ctx, graph.ReadPoint{KG: s.kg.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	objects, err := snap.ScanObjects(s.e.ctx, graph.ObjectID{}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	names := map[graph.ObjectID]string{}
	for _, o := range objects {
		if o.SeqTo == 0 {
			ot, _ := reg.ObjectTypeByNo(o.TypeNo)
			names[o.ID] = ot.Name + ":" + o.Name
		}
	}
	links, err := snap.ScanLinks(s.e.ctx, graph.LinkID{}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range links {
		if l.SeqTo != 0 {
			continue
		}
		lt, _ := reg.LinkTypeByNo(l.TypeNo)
		line := fmt.Sprintf("%s %s>%s", lt.Name, ctlName(names, l.Src), ctlName(names, l.Dst))
		if basis {
			line += fmt.Sprintf(" %s %v", l.Basis, l.SourceRefs)
		}
		out = append(out, line)
	}
	sort.Strings(out)
	return out
}

// ctlName is the name of an object the KG has open, or says that it has none.
func ctlName(names map[graph.ObjectID]string, id graph.ObjectID) string {
	if n, ok := names[id]; ok {
		return n
	}
	return "(not open " + id.String() + ")"
}

// ctlRun runs a capture to its end on the server at the n-th time of the tests (13 hours apart) and gives its report.
func ctlRun(v *flwServer, t *testing.T, c ctlCapture, n int) ingest.RunReport {
	t.Helper()
	return flwWhole(v, t, ctlFiles(c), rdfT0.Add(time.Duration(n)*13*time.Hour)).Report
}

// ctlProblems is the problems the records of the KG have, as dataset/key/kind, in that order.
func ctlProblems(s *rdfSetup, t *testing.T) string {
	t.Helper()
	return s.e.text(t, fmt.Sprintf(`SELECT COALESCE(string_agg(d.dataset_id || '/' || p.key || '/' || p.kind, ' ' ORDER BY d.dataset_id, p.key COLLATE "C", p.kind), '')
		FROM "s_%d".record_problem p JOIN source_dataset d ON d.dataset_no = p.dataset_no`, s.ref.KGNo))
}

// ctlUnsolved is how many references of the From ends of the records of the KG are not solved (the mapping of the tests has no link
// definition: every one is of a context).
func ctlUnsolved(s *rdfSetup, t *testing.T) int {
	t.Helper()
	return s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".record_ref WHERE role = %d AND state <> %d`, s.ref.KGNo, pgschema.RefRoleLinkFrom, pgschema.RefResolved))
}

// ctlNew is a setup of the tests with a server that runs the new flow on it.
func ctlNew(t *testing.T) (*rdfSetup, *flwServer) {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, ctlSource, ctlMapping))
	v := flwServerOf(s, t, "server-a", nil)
	v.sizes.LinkLines = 3
	return s, v
}
