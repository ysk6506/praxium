package ingestpgcheck

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The KG the files of every object of a generated world make on the new flow, held to the one the development loader makes from the same
// world, object by object (ADR-0086 decision 34): the objects of a type are keyed as the loader keys them, so their ids are the loader's.

// ipcSide is what a KG has of the types the comparison covers: the objects by id (their type, name and values) and the links.
type ipcSide struct {
	objects map[graph.ObjectID]string
	types   map[graph.ObjectID]string
	links   map[string]bool
}

// ipcSomeValues is the values of an object of the properties given, the volatile ones too, by the name of the property. A volatile value
// is read for those properties only, one read each.
func ipcSomeValues(e *ipcEnv, snap graph.Snapshot, o graph.ObjectRow, ot model.ObjectType, props map[string]bool) (map[string]string, error) {
	vals := map[string]string{}
	for no, a := range o.Attrs {
		if ref, ok := e.reg.PropertyByNo(no); ok && a.Value != nil && props[ref.Property.Name] {
			vals[ref.Property.Name] = fmt.Sprint(a.Value)
		}
	}
	for _, p := range e.reg.EffectiveProperties(ot.ID) {
		if p.EffectiveHistory() != model.HistoryVolatile || !props[p.Name] {
			continue
		}
		vr, ok, err := snap.Volatile(e.ctx, o.ID, p.AttrNo)
		if err != nil {
			return nil, err
		}
		if ok && vr.Value != nil {
			vals[p.Name] = fmt.Sprint(vr.Value)
		}
	}
	return vals, nil
}

// ipcReadBoth reads the KG of the files and the loader's side by side.
func ipcReadBoth(e *ipcEnv, files, loaded graph.KGID, props map[string]map[string]bool, contexts map[string]bool) (got, want ipcSide) {
	e.t.Helper()
	done := make(chan error, 1)
	go func() {
		var err error
		want, err = ipcRead(e, loaded, props, contexts)
		done <- err
	}()
	got, err := ipcRead(e, files, props, contexts)
	if werr := <-done; err == nil {
		err = werr
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return got, want
}

// ipcRead reads a KG: the objects of the types given, with the values of the properties given by type, and the links from them whose type
// is one of the context of their type.
func ipcRead(e *ipcEnv, kg graph.KGID, props map[string]map[string]bool, contexts map[string]bool) (ipcSide, error) {
	s := ipcSide{objects: map[graph.ObjectID]string{}, types: map[graph.ObjectID]string{}, links: map[string]bool{}}
	snap, err := e.pst.Snapshot(e.ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadLatest})
	if err != nil {
		return s, err
	}
	rows, err := snap.ScanObjects(e.ctx, graph.ObjectID{}, 1<<30)
	if err != nil {
		return s, err
	}
	for _, o := range rows {
		ot, _ := e.reg.ObjectTypeByNo(o.TypeNo)
		if props[ot.ID.String()] == nil || o.SeqTo != 0 {
			continue
		}
		vals, err := ipcSomeValues(e, snap, o, ot, props[ot.ID.String()])
		if err != nil {
			return s, err
		}
		names := make([]string, 0, len(vals))
		for k := range vals {
			names = append(names, k)
		}
		sort.Strings(names)
		var b strings.Builder
		fmt.Fprintf(&b, "%s %q", ot.Name, o.Name)
		for _, k := range names {
			fmt.Fprintf(&b, " %s=%q", k, vals[k])
		}
		s.objects[o.ID], s.types[o.ID] = b.String(), ot.ID.String()
	}
	links, err := snap.ScanLinks(e.ctx, graph.LinkID{}, 1<<30)
	if err != nil {
		return s, err
	}
	for _, l := range links {
		lt, _ := e.reg.LinkTypeByNo(l.TypeNo)
		if l.SeqTo == 0 && s.types[l.Src] != "" && contexts[s.types[l.Src]+" "+lt.ID.String()] {
			s.links[fmt.Sprintf("%s %s %s", lt.Name, l.Src, l.Dst)] = true
		}
	}
	return s, nil
}

// ipcWhole is how the comparison came out: the types of the world, the ones whose every object the files carry, the ones of those whose
// keys have a context, and what differs, by type.
type ipcWhole struct {
	world, carried, withContext []string
	left                        map[string]string
	differ                      map[string][]string
}

// ipcCompare runs the files of every object of the world and holds the KG to the loader's.
func ipcCompare(t *testing.T, seed uint64, scale int64) ipcWhole {
	e := ipcOpen(t)
	_, truth := ipcWorld(t, e.reg, seed, scale, true)
	w, err := ipcReadWorld(e.reg, truth)
	if err != nil {
		t.Fatal(err)
	}
	groups, left := w.groups()
	source, mapping, files := w.definitions(groups)
	// the loader fills its KG while the files are read into the other; the test waits for it however it ends
	var dev graph.KG
	var devErr error
	var loading sync.WaitGroup
	loading.Add(1)
	go func() {
		defer loading.Done()
		dev, devErr = ipcDevelop(e, truth)
	}()
	defer loading.Wait()
	s := ipcAttach(e, source, mapping)
	rep := ipcSucceeded(e, s, files)
	if loading.Wait(); devErr != nil {
		t.Fatal(devErr)
	}
	if len(rep.Problems) != 0 || len(rep.Warnings) != 0 {
		t.Errorf("the run of the world has problems %s and warnings %v", ipcProblems(rep), rep.Warnings)
	}
	out := ipcWhole{left: map[string]string{}, differ: map[string][]string{}}
	props, contexts := map[string]map[string]bool{}, map[string]bool{}
	ctxTypes := map[string]bool{}
	for _, g := range groups {
		kp := w.keyOf[g.path]
		ty := kp.typ.ID.String()
		if props[ty] == nil {
			props[ty] = map[string]bool{}
		}
		for _, p := range g.props {
			props[ty][p] = true
		}
		props[ty]["name"] = props[ty]["name"] || w.named(g)
		if kp.link != "" {
			contexts[ty+" "+kp.link] = true
			ctxTypes[ty] = true
		}
	}
	for ty, why := range left {
		delete(props, ty)
		out.left[ty] = fmt.Sprint(why)
	}
	seen := map[string]bool{}
	for _, id := range w.order {
		seen[w.objects[id].rec.Type] = true
	}
	for ty := range seen {
		out.world = append(out.world, ty)
	}
	for ty := range props {
		out.carried = append(out.carried, ty)
		if ctxTypes[ty] {
			out.withContext = append(out.withContext, ty)
		}
	}
	sort.Strings(out.world)
	sort.Strings(out.carried)
	sort.Strings(out.withContext)
	got, want := ipcReadBoth(e, e.kg.ID, dev.ID, props, contexts)
	ipcDiffer(got, want, out.differ)
	return out
}

// ipcDiffer puts what differs between the KG of the files and the loader's under the type it is of.
func ipcDiffer(got, want ipcSide, differ map[string][]string) {
	for id, text := range want.objects {
		if got.objects[id] != text {
			differ[want.types[id]] = append(differ[want.types[id]], fmt.Sprintf("%s: %s, the loader's %s", id, got.objects[id], text))
		}
	}
	for id, text := range got.objects {
		if _, ok := want.objects[id]; !ok {
			differ[got.types[id]] = append(differ[got.types[id]], fmt.Sprintf("%s only in the KG of the files: %s", id, text))
		}
	}
	for l := range want.links {
		if !got.links[l] {
			differ[ipcLoaderLinks] = append(differ[ipcLoaderLinks], l)
		}
	}
	for l := range got.links {
		if !want.links[l] {
			differ[ipcFilesLinks] = append(differ[ipcFilesLinks], l)
		}
	}
}

// The keys of what differs in the links: the links of a context the loader's KG has and the KG of the files does not, and the other way.
const (
	ipcLoaderLinks = "links only the loader's KG has"
	ipcFilesLinks  = "links only the KG of the files has"
)

// What the comparison of the world of seed 7 and scale 500 (the smallest the generator makes) measured, frozen (ADR-0131): the types of
// its objects, the ones whose every object a mapping of the new flow can write the key of, as the loader keys it, the ones of those keyed
// through a context (a parent, up to the depth a mapping writes), and why the objects of the other types are left out.
const (
	ipcFrozenWorldTypes   = 67
	ipcFrozenCarried      = 63
	ipcFrozenWithContext  = 32
	ipcFrozenContextLinks = 310
)

var ipcFrozenLeft = map[string]string{
	"ot.bmc":            "map[a key of properties that also names a scheme:9]",
	"ot.mlag_domain":    "map[a key with a set component:1]",
	"ot.rack":           "map[its parents nest deeper than a mapping may write:1]",
	"ot.storage_volume": "map[a key of properties that also names a scheme:4]",
}

// Every object of a generated world, of every type a mapping can write the key of (the types keyed through a context too), read from files
// by the new flow, is the object the development loader makes: the same id (the same key), the same name and the same values. A type is
// left out only for a reason that is a limit of a mapping of this build, and the reasons are frozen. The links that a context declares
// (from the object to its parent) are not made by the new flow yet: the KG of the files has none of them and no link the loader's lacks
// (ADR-0131, a known limit).
//
// [REQ-997]
func TestIpcEveryObjectOfTheWorldKeyedAsTheLoaderKeysItIsTheLoadersObjectAndTheLinksOfTheContextsAreNotMadeYet(t *testing.T) {
	out := ipcCompare(t, 7, 500)
	if len(out.world) != ipcFrozenWorldTypes || len(out.carried) != ipcFrozenCarried || len(out.withContext) != ipcFrozenWithContext {
		t.Errorf("the world has %d types, %d of them carried, %d keyed through a context; %d, %d and %d were frozen", len(out.world), len(out.carried),
			len(out.withContext), ipcFrozenWorldTypes, ipcFrozenCarried, ipcFrozenWithContext)
	}
	if fmt.Sprint(out.left) != fmt.Sprint(ipcFrozenLeft) {
		t.Errorf("the types left out are %v; %v was frozen", out.left, ipcFrozenLeft)
	}
	kinds := make([]string, 0, len(out.differ))
	for k := range out.differ {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		if k == ipcLoaderLinks {
			continue
		}
		v := out.differ[k]
		sort.Strings(v)
		t.Errorf("%s: %d differ, first %v", k, len(v), v[:min(3, len(v))])
	}
	if n := len(out.differ[ipcLoaderLinks]); n != ipcFrozenContextLinks {
		t.Errorf("%d links of a context are not in the KG of the files; %d were frozen", n, ipcFrozenContextLinks)
	}
}
