package ingestpgcheck

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/devload"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The view the old acceptance checks held two KGs by (ingestcheck/view_test.go): for each object type the example files describe, the
// property that names an object across the two KGs and the properties the files carry, and the links the files carry. The ids of the
// objects differ between a KG the files make and one the development loader makes (the loader keys an object by the truth, the mapping
// by the keys of the files), so the comparison goes by these.

var ipcCovered = map[string]struct {
	align string
	props []string
}{
	"Rack":           {"name", []string{"name", "total_u"}},
	"PhysicalServer": {"serial_number", []string{"manufacturer", "serial_number", "power_state"}},
	"HypervisorHost": {"hostname", []string{"hostname"}},
	"VirtualMachine": {"name", []string{"name", "power_state"}},
}

// ipcCoveredLinks are the links the files carry, as (type, source type, target type).
var ipcCoveredLinks = map[string][2]string{
	"MOUNTED_IN/PhysicalServer": {"PhysicalServer", "Rack"},
	"RUNS_ON/VirtualMachine":    {"VirtualMachine", "HypervisorHost"},
	"RUNS_ON/HypervisorHost":    {"HypervisorHost", "PhysicalServer"},
}

// ipcKGView is a KG reduced to what the two ways of filling it must agree on.
type ipcKGView struct {
	objects map[string]map[string]string // "Type|align" -> property -> value
	links   map[string]bool              // "LINK|Type|align|Type|align"
}

// ipcValues is the values of an object, the volatile ones too, by the name of the property.
func ipcValues(e *ipcEnv, snap graph.Snapshot, o graph.ObjectRow, ot model.ObjectType) map[string]string {
	e.t.Helper()
	vals := map[string]string{}
	for no, a := range o.Attrs {
		if ref, ok := e.reg.PropertyByNo(no); ok && a.Value != nil {
			vals[ref.Property.Name] = fmt.Sprint(a.Value)
		}
	}
	for _, p := range e.reg.EffectiveProperties(ot.ID) {
		if p.EffectiveHistory() != model.HistoryVolatile {
			continue
		}
		if vr, ok, err := snap.Volatile(e.ctx, o.ID, p.AttrNo); err != nil {
			e.t.Fatal(err)
		} else if ok && vr.Value != nil {
			vals[p.Name] = fmt.Sprint(vr.Value)
		}
	}
	return vals
}

// ipcView reads the view of a KG of the environment's store.
func ipcView(e *ipcEnv, kg graph.KGID) ipcKGView {
	e.t.Helper()
	snap, err := e.pst.Snapshot(e.ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		e.t.Fatal(err)
	}
	rows, err := snap.ScanObjects(e.ctx, graph.ObjectID{}, 1<<30)
	if err != nil {
		e.t.Fatal(err)
	}
	v := ipcKGView{objects: map[string]map[string]string{}, links: map[string]bool{}}
	name := map[graph.ObjectID]string{}
	for _, o := range rows {
		ot, _ := e.reg.ObjectTypeByNo(o.TypeNo)
		c, ok := ipcCovered[ot.Name]
		if !ok || o.SeqTo != 0 {
			continue
		}
		vals := ipcValues(e, snap, o, ot)
		if vals[c.align] == "" {
			e.t.Fatalf("%s %s has no %s", ot.Name, o.ID, c.align)
		}
		key := ot.Name + "|" + vals[c.align]
		if _, dup := v.objects[key]; dup {
			e.t.Fatalf("two objects share %s", key)
		}
		kept := map[string]string{}
		for _, p := range c.props {
			if x, ok := vals[p]; ok {
				kept[p] = x
			}
		}
		v.objects[key] = kept
		name[o.ID] = key
	}
	links, err := snap.ScanLinks(e.ctx, graph.LinkID{}, 1<<30)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, l := range links {
		lt, _ := e.reg.LinkTypeByNo(l.TypeNo)
		a, b := name[l.Src], name[l.Dst]
		if a == "" || b == "" || l.SeqTo != 0 {
			continue
		}
		if ends, ok := ipcCoveredLinks[lt.Name+"/"+ipcTypeOf(a)]; ok && ipcTypeOf(b) == ends[1] {
			v.links[lt.Name+"|"+a+"|"+b] = true
		}
	}
	return v
}

func ipcTypeOf(key string) string {
	for i := 0; i < len(key); i++ {
		if key[i] == '|' {
			return key[:i]
		}
	}
	return key
}

// diff lists what differs, at most a few lines, for a failure message.
func (v ipcKGView) diff(w ipcKGView) []string {
	var out []string
	for k, props := range v.objects {
		other, ok := w.objects[k]
		if !ok {
			out = append(out, "only in the first: "+k)
			continue
		}
		for p, x := range props {
			if other[p] != x {
				out = append(out, fmt.Sprintf("%s.%s: %q vs %q", k, p, x, other[p]))
			}
		}
		for p := range other {
			if _, ok := props[p]; !ok {
				out = append(out, fmt.Sprintf("%s.%s: missing in the first", k, p))
			}
		}
	}
	for k := range w.objects {
		if _, ok := v.objects[k]; !ok {
			out = append(out, "only in the second: "+k)
		}
	}
	for k := range v.links {
		if !w.links[k] {
			out = append(out, "link only in the first: "+k)
		}
	}
	for k := range w.links {
		if !v.links[k] {
			out = append(out, "link only in the second: "+k)
		}
	}
	sort.Strings(out)
	if len(out) > 12 {
		out = out[:12]
	}
	return out
}

// ipcDeveloped loads the truth with the development loader into a KG of its own, in the environment's store.
func ipcDeveloped(e *ipcEnv, truth []byte) graph.KG {
	e.t.Helper()
	kg, err := ipcDevelop(e, truth)
	if err != nil {
		e.t.Fatal(err)
	}
	return kg
}

// ipcDevelop is ipcDeveloped for a goroutine of the test: it gives the error. The KG the files are read into is the production one; the
// loader's is a test KG beside it, with a clock and ids of its own.
func ipcDevelop(e *ipcEnv, truth []byte) (graph.KG, error) {
	ids := kernel.NewRandomIDs(kernel.NewSeededRng(5))
	clock := kernel.NewManualClock(ipcStart)
	id, err := kernel.NewID[graph.KGKind](ids, "kg")
	if err != nil {
		return graph.KG{}, err
	}
	kg, err := e.pst.CreateKG(e.ctx, graph.KG{ID: id, Name: "dev", Role: graph.RoleTest, State: graph.StateBuilding, DefinitionSetHash: e.reg.Hash(),
		CreatedAt: clock.Now()})
	if err != nil {
		return graph.KG{}, err
	}
	_, err = (devload.Loader{Store: e.pst, Reg: e.reg, Clock: clock, IDs: ids}).Load(e.ctx, kg.ID, bytes.NewReader(truth))
	return kg, err
}

// ipcTypes counts the objects of a view by type, and the links by "LINK/source type".
func ipcTypes(v ipcKGView) (objects, links map[string]int) {
	objects, links = map[string]int{}, map[string]int{}
	for k := range v.objects {
		objects[ipcTypeOf(k)]++
	}
	for k := range v.links {
		parts := strings.SplitN(k, "|", 3)
		links[parts[0]+"/"+parts[1]]++
	}
	return objects, links
}
