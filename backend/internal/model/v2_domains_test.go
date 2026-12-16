package model_test

import (
	"sort"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

func sorted(in []string) []string {
	sort.Strings(in)
	return in
}

// [REQ-421] [REQ-1550]
// The answers of the standard model among the types of version 1 are the ones version 1 gave: for every link type and pair of types
// that version 1 allowed, version 2 allows it with the same cardinality and parameters. (The tables in testdata hold the answers of
// the whole model and are made again when types are added; this test is what says no old answer moved.)
func TestV2AnswersAmongTheTypesOfVersionOneAreKept(t *testing.T) {
	older, err := model.NewRegistry(readV1(t))
	if err != nil {
		t.Fatal(err)
	}
	newer, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	for _, lt := range older.LinkTypes() {
		nlt, ok := newer.LinkType(lt.ID)
		if !ok {
			t.Fatalf("the link type %s is gone", lt.Name)
		}
		for _, from := range older.ObjectTypes() {
			for _, to := range older.ObjectTypes() {
				ob, okOld := older.BindingFor(from.ID, to.ID, lt.ID)
				if !okOld {
					continue
				}
				nb, okNew := newer.BindingFor(from.ID, to.ID, nlt.ID)
				if !okNew || nb.Cardinality != ob.Cardinality || nb.ID != ob.ID {
					t.Fatalf("%s %s -> %s: version 1 answered %s %s, version 2 %v %s", lt.Name, from.Name, to.Name, ob.ID, ob.Cardinality, okNew, nb.ID)
				}
			}
		}
	}
}

// [REQ-1553] [REQ-1557]
// Racks of the 19-inch standard and of Open Rack v3 are in one KG and are asked the same way: one walk from the site gives both, the
// standard and the way they are powered and cooled are values of the rack, the parts of the new standard (busbar, manifold, connector,
// tray) are objects joined to the rack by the link types that were there, and the racks and servers point at a product that is one object.
func TestV2RacksOfSeveralStandardsInOneKG(t *testing.T) {
	s := newSynth(t)
	site := s.obj("Site", "site-a.example.test", nil, nil)
	inSite := map[string]graph.ObjectID{"lt.located_in": site}
	rack19 := s.obj("Rack", "r19-01", inSite, map[string]any{"total_u": int64(42), "rack_standard": "eia_310_19", "unit_kind": "u", "unit_height_mm": "44.45",
		"power_delivery": "pdu_outlet", "cooling_method": "air"})
	rackOR := s.obj("Rack", "or3-01", inSite, map[string]any{"total_u": int64(48), "rack_standard": "ocp_open_rack_v3", "unit_kind": "ou", "unit_height_mm": "48",
		"power_delivery": "busbar_48v", "cooling_method": "direct_liquid"})
	s.link("LOCATED_IN", rack19, site)
	s.link("LOCATED_IN", rackOR, site)
	busbar := s.obj("RackBusbar", "bus-or3-01", nil, nil)
	shelf := s.obj("PowerShelf", "shelf-or3-01", nil, nil)
	manifold := s.obj("CoolantManifold", "mf-or3-01", nil, nil)
	conn := s.obj("QuickConnector", "qc-or3-01", map[string]graph.ObjectID{"lt.part_of": manifold}, nil)
	tray := s.obj("EquipmentTray", "tray-or3-01", nil, nil)
	srv19 := s.obj("PhysicalServer", "srv-19-01", nil, nil)
	srvOR := s.obj("PhysicalServer", "srv-or3-01", nil, nil)
	prodRack := s.obj("RackProduct", "ORv3 reference rack", nil, map[string]any{"product_kind": "rack", "manufacturer": "ACME", "product_name": "ORv3 reference rack", "rack_standard": "ocp_open_rack_v3"})
	prodSrv := s.obj("ServerProduct", "2U reference server", nil, map[string]any{"product_kind": "server", "manufacturer": "ACME", "product_name": "2U reference server"})
	s.link("PART_OF", busbar, rackOR)
	s.link("POWERED_BY", busbar, shelf)
	s.link("PART_OF", manifold, rackOR)
	s.link("PART_OF", conn, manifold)
	s.link("MOUNTED_IN", srv19, rack19)
	s.link("MOUNTED_IN", srvOR, rackOR)
	s.link("MOUNTED_IN", srvOR, tray)
	s.link("POWERED_BY", srvOR, busbar)
	s.link("COOLED_BY", srvOR, manifold)
	s.link("INSTANCE_OF", rackOR, prodRack)
	s.link("INSTANCE_OF", srv19, prodSrv)
	s.link("INSTANCE_OF", srvOR, prodSrv)
	s.apply()

	s.want("the racks of the site", s.walk(site, "<LOCATED_IN"), "r19-01", "or3-01")
	s.want("the servers of the product", sorted(s.walk(prodSrv, "<INSTANCE_OF")), "srv-19-01", "srv-or3-01")
	s.want("what feeds the 48V server", s.walk(srvOR, "POWERED_BY", "POWERED_BY"), "shelf-or3-01")
	s.want("what cools the 48V server", s.walk(srvOR, "COOLED_BY", "<PART_OF"), "qc-or3-01")
	s.want("the rack of the connector", s.walk(conn, "PART_OF", "PART_OF"), "or3-01")
	if got := s.attr(rackOR, "rack_standard"); got != "ocp_open_rack_v3" {
		t.Errorf("the standard of the rack = %v", got)
	}
	if got := s.attr(rack19, "unit_height_mm"); got == nil {
		t.Error("the unit height of the 19-inch rack was not kept")
	}
}
