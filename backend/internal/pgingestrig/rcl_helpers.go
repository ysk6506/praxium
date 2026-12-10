package pgingestrig

import (
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"time"
)

// The world: the first source has racks, servers (a server that is held by a rule, and two records that stand for one server), and virtual
// machines; the second source finds the racks and the servers the first one made and says where more servers are mounted.
// The key a mount finds its rack by (tag) is not the identity of the rack (rack_id), so that two racks can have one tag.
const RclSourceA = `{"id":"src_rcl_a","name":"rcl a","adapter":"file","datasets":[
 {"id":"ds_rk","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]},
 {"id":"ds_sv","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"rack_tag"},{"name":"pos"},{"name":"flag"}]},
 {"id":"ds_vm","parser":"csv","natural_key":["uuid"],"columns":[{"name":"uuid"}]}]}`

const RclMappingA = `{"refinements":[{"id":"r_sv","input":"ds_sv","ops":[{"op":"filter","column":"flag","in":["on"]}]}],
"feeds":[
 {"id":"f_rk","dataset":"ds_rk","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]},
 {"id":"f_sv","dataset":"r_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_vm","dataset":"ds_vm","object_type":"VirtualMachine","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"uuid"}],
  "identity":[{"scheme":"vm_instance_uuid","column":"uuid","priority":1}]}],
"links":[{"id":"l_mounted","link_type":"MOUNTED_IN","from":{"feed":"f_sv","columns":["rack_tag"]},"to":{"feed":"f_rk","columns":["tag"]},"condition":"same_key","basis":"declared",
  "attributes":[{"attribute":"position_u","column":"pos"},{"attribute":"face","value":"front"}]}]}`

const RclSourceB = `{"id":"src_rcl_b","name":"rcl b","adapter":"file","datasets":[
 {"id":"ds_rkb","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]},
 {"id":"ds_mt","parser":"csv","natural_key":["mount_id"],"columns":[{"name":"mount_id"},{"name":"mfr"},{"name":"serial"},{"name":"rack_tag"},{"name":"pos"}]}]}`

// rclMappingBOwn is the second source with racks and servers of its own (its feeds make objects): the old pipeline keeps the identities of
// a source apart from the other sources', so this is the second source the old pipeline can be held to.
const RclMappingBOwn = `{"feeds":[
 {"id":"f_rkb","dataset":"ds_rkb","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"rack_id"}],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]},
 {"id":"f_mt","dataset":"ds_mt","object_type":"PhysicalServer","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"mount_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}],
"links":[{"id":"l_mount_b","link_type":"MOUNTED_IN","from":{"feed":"f_mt","columns":["rack_tag"]},"to":{"feed":"f_rkb","columns":["tag"]},"condition":"same_key","basis":"declared",
  "attributes":[{"attribute":"position_u","column":"pos"}]}]}`

// the second source finds the racks and the servers the first one made (its feeds make no object) and says where more servers are mounted
const RclMappingB = `{"feeds":[
 {"id":"f_rkb","dataset":"ds_rkb","object_type":"Rack","basis":"declared","attributes":[],
  "identity":[{"components":[{"property":"asset_tag","column":"rack_id"}],"priority":1}]},
 {"id":"f_mt","dataset":"ds_mt","object_type":"PhysicalServer","basis":"observed","attributes":[],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]}],
"links":[{"id":"l_mount_b","link_type":"MOUNTED_IN","from":{"feed":"f_mt","columns":["rack_tag"]},"to":{"feed":"f_rkb","columns":["tag"]},"condition":"same_key","basis":"declared",
  "attributes":[{"attribute":"position_u","column":"pos"}]}]}`

// rclTextsA are the rows of the datasets of the first source, as "rack_id,tag" and "asset_id,mfr,serial,rack_tag,pos,flag" and "uuid".
func RclTextsA(racks, servers, vms []string) PgiTexts {
	return PgiTexts{
		"ds_rk": "rack_id,tag\n" + IdnJoin(racks...),
		"ds_sv": "asset_id,mfr,serial,rack_tag,pos,flag\n" + IdnJoin(servers...),
		"ds_vm": "uuid\n" + IdnJoin(vms...),
	}
}

func RclTextsB(racks, mounts []string) PgiTexts {
	return PgiTexts{"ds_rkb": "rack_id,tag\n" + IdnJoin(racks...), "ds_mt": "mount_id,mfr,serial,rack_tag,pos\n" + IdnJoin(mounts...)}
}

// rclMaker is the computer of the links of the plans.
func RclMaker(t TB, s *RdfSetup, plans map[int64]*ingest.Plan) *ingest.LinkComputer {
	t.Helper()
	return ingest.NewLinkComputer(plans, RcpHasher(t, s))
}

// rclStart is the start of the computation of the links of the plans, with the size of a page given (0 is the default).
func RclStart(plans map[int64]*ingest.Plan, lines int) ingest.RecomputeLinksStart {
	return ingest.RecomputeLinksStart{Lines: lines, Defs: ingest.RecomputeLinkDefsOf(plans)}
}

// rclObjects does the computation of the objects of a run whose expansion is done.
func RclObjects(s *RdfSetup, t TB, l ingest.RunLease, plans map[int64]*ingest.Plan, at string, objectMax int) {
	t.Helper()
	start := ingest.RecomputeStart{Seen: at, Schemes: s.Plan.SchemeNumbers(), ObjectMax: objectMax}
	if _, err := ingest.RunRecompute(s.E.Ctx, s.E.St, l, start, ingest.NewObjectComputer(plans, RcpHasher(t, s), start)); err != nil {
		t.Fatal(err)
	}
}

// rclDo does the computation of the links of a run whose objects are done, from where it stands.
func RclDo(s *RdfSetup, t TB, l ingest.RunLease, plans map[int64]*ingest.Plan, lines int) ingest.RecomputeLinksCounts {
	t.Helper()
	counts, err := ingest.RunRecomputeLinks(s.E.Ctx, s.E.St, l, RclStart(plans, lines), RclMaker(t, s, plans))
	if err != nil {
		t.Fatal(err)
	}
	return counts
}

// rclPlans is the plans of a setup.
func RclPlans(s *RdfSetup) map[int64]*ingest.Plan { return map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan} }

// rclKnown is the first source and the second one put into a KG, with the setup of each and the plans of both.
type RclKnown struct {
	A, B  *RdfSetup
	Plans map[int64]*ingest.Plan
}

// rclTwo is a KG with the two sources attached, the second one with the mapping given.
func RclTwo(t TB, mappingB string) RclKnown {
	t.Helper()
	a := RdfNew(t, PgiPlan(t, RclSourceA, RclMappingA))
	planB := PgiPlan(t, RclSourceB, mappingB)
	b := &RdfSetup{E: a.E, Kg: a.Kg, Plan: planB, Ref: a.E.Attach(t, a.Kg, planB)}
	return RclKnown{A: a, B: b, Plans: map[int64]*ingest.Plan{a.Ref.SrcNo: a.Plan, b.Ref.SrcNo: b.Plan}}
}

// rclPrepare does the first steps of a run of a source whose texts are given, up to the end of the computation of the objects, and says
// whether the whole of the source is expanded (full).
func RclPrepare(s *RdfSetup, t TB, texts PgiTexts, at time.Time, full bool) ingest.RunLease {
	t.Helper()
	return RclPrepareMax(s, t, texts, at, full, 0)
}

// rclPrepareMax is rclPrepare with the most lines an object may have (0 is the default).
func RclPrepareMax(s *RdfSetup, t TB, texts PgiTexts, at time.Time, full bool, objectMax int) ingest.RunLease {
	t.Helper()
	l, _ := IdnPipeline(s, t, texts, at, 0)
	RcpExpand(s, t, l, full)
	RclObjects(s, t, l, RclPlans(s), at.UTC().Format(time.RFC3339), objectMax)
	return l
}
