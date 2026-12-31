package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What the reference model says the KG must hold, and what it holds (ADR-0266): the objects with their ids, the records under them, their values, identifiers and links.
// A value that the rules do not fix (an identifier two bundles claim, a link two records of one object give another rack) is a set of allowed values.

// idwWait is how long the server is given to come to what the model says.
var idwWait = flag.Duration("idw.wait", 15*time.Second, "how long the identity tests wait for the server to come to what the reference model says")

// idwModel is the model of one object type with the ids and the order of keys the server has: the id of a key is the one of the graph, and two keys of one scheme are
// ordered by the signature of the key (ingest.ExceptionKeyHash is the signature the identification makes).
func idwModel(typeName string) *idmModel {
	reg, err := model.LoadStandard()
	if err != nil {
		panic(err)
	}
	ot, ok := reg.ObjectTypeByName(typeName)
	if !ok {
		panic(typeName)
	}
	nat := func(k idmKey) string {
		parts := idwParts(k)
		id, err := graph.NewObjectID(ot.ID, parts)
		if err != nil {
			panic(err)
		}
		return id.String()
	}
	order := func(k idmKey) string {
		if k.scheme == "C" {
			return k.value
		}
		name, value := idwStrong(k)
		h, ok := ingest.ExceptionKeyHash(name, value)
		if !ok {
			panic(name)
		}
		return string(h[:])
	}
	return idmNew(nat, order)
}

// idwStrong are the name and the value of a server key as a decision keeps them.
func idwStrong(k idmKey) (string, string) {
	switch k.scheme {
	case "S":
		return "pr.serialized.manufacturer+pr.serialized.serial_number", model.JoinKeyValue("Acme", k.value)
	case "U":
		return "pr.physical_server.system_uuid", k.value
	}
	return "is.bmc_mac", k.value
}

func idwParts(k idmKey) []graph.KeyPart {
	property := func(ref, value string) graph.KeyPart {
		return graph.KeyPart{Kind: graph.PartProperty, Ref: ref, Value: value}
	}
	switch k.scheme {
	case "S":
		return []graph.KeyPart{property("pr.serialized.manufacturer", "Acme"), property("pr.serialized.serial_number", k.value)}
	case "U":
		return []graph.KeyPart{property("pr.physical_server.system_uuid", k.value)}
	case "M":
		return []graph.KeyPart{{Kind: graph.PartScheme, Ref: "is.bmc_mac", Value: k.value}}
	}
	parent, socket, _ := strings.Cut(k.value, "|")
	id, err := kernel.ParseID[graph.ObjectKind](parent)
	if err != nil {
		panic(err)
	}
	return []graph.KeyPart{{Kind: graph.PartContext, Ref: "lt.part_of", Objects: []graph.ObjectID{id}}, property("pr.cpu.socket_id", socket)}
}

func idwServerRecord(r idwServer) idmRec {
	var out idmRec
	for _, k := range []idmKey{{"S", r.s}, {"U", r.u}, {"M", r.m}} {
		if k.value != "" {
			out.keys, out.declared = append(out.keys, k), append(out.declared, k.String())
		}
	}
	return out
}

// computeModel computes the servers, and then the processors under the server ids, from what was read.
func (w *idwWorld) computeModel() {
	w.model.recs = map[string]idmRec{}
	for name, r := range w.read.servers {
		w.model.recs[name] = idwServerRecord(r)
	}
	w.model.compute()
	owner := map[string]string{}
	for _, b := range w.model.out {
		for _, k := range b.keys {
			owner[k.String()] = b.id
		}
	}
	w.children.recs = map[string]idmRec{}
	for name, c := range w.read.cpus {
		parent := c.by + ":" + c.parent
		rec := idmRec{declared: []string{parent + "/" + c.socket}}
		if id, ok := owner[parent]; ok {
			rec.keys = []idmKey{{"C", id + "|" + c.socket}}
		}
		w.children.recs[name] = rec
	}
	w.children.compute()
}

// idwState is the objects of a KG: by "server <id>" or "cpu <id>", the values each field may have ("" for a field that may be absent).
type idwState map[string]map[string][]string

func (s idwState) set(obj, field string, allowed ...string) {
	if s[obj] == nil {
		s[obj] = map[string][]string{}
	}
	s[obj][field] = allowed
}

// best is the record whose value an object keeps among those that give one (ADR-0264): the source that is first, then the record opened last, then the natural key.
func (w *idwWorld) best(names []string, value func(string) string) string {
	var from []string
	for _, n := range names {
		if value(n) != "" {
			from = append(from, n)
		}
	}
	if len(from) == 0 {
		return ""
	}
	return value(slices.MinFunc(from, func(a, b string) int {
		if d := strings.Compare(idwSourceOf(a), idwSourceOf(b)); d != 0 {
			return d
		}
		if d := w.opened[b] - w.opened[a]; d != 0 {
			return d
		}
		return strings.Compare(a[2:], b[2:])
	}))
}

func idwRecords(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = idwSourceOf(n) + "/" + n[2:]
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// expected is the KG the model says.
func (w *idwWorld) expected() idwState {
	out := idwState{}
	claims := map[string]map[string]bool{}
	for _, b := range w.model.out {
		for _, n := range b.recs {
			if m := w.read.servers[n].m; m != "" {
				if claims[m] == nil {
					claims[m] = map[string]bool{}
				}
				claims[m][b.id] = true
			}
		}
	}
	for _, b := range w.model.out {
		w.expectedServer(out, b)
		for m, by := range claims {
			switch {
			case by[b.id] && len(by) == 1:
				out.set("server "+b.id, "bmc_mac "+m, "yes")
			case by[b.id]:
				out.set("server "+b.id, "bmc_mac "+m, "yes", "")
			}
		}
	}
	for _, b := range w.children.out {
		obj := "cpu " + b.id
		of := func(f func(idwCPU) string) func(string) string {
			return func(n string) string { return f(w.read.cpus[n]) }
		}
		parent, _, _ := strings.Cut(b.keys[0].value, "|")
		out.set(obj, "records", idwRecords(b.recs))
		out.set(obj, "name", w.best(b.recs, func(n string) string { return n[2:] }))
		out.set(obj, "vendor", w.best(b.recs, of(func(c idwCPU) string { return c.vendor })))
		out.set(obj, "part_of", parent)
	}
	return out
}

func (w *idwWorld) expectedServer(out idwState, b idmBundle) {
	obj := "server " + b.id
	out.set(obj, "records", idwRecords(b.recs))
	out.set(obj, "name", w.best(b.recs, func(n string) string { return n[2:] }))
	for field, value := range map[string]func(idwServer) string{
		"hostname":      func(r idwServer) string { return r.host },
		"serial_number": func(r idwServer) string { return r.s },
		"manufacturer":  func(r idwServer) string { return idwMfr(r.s) },
		"system_uuid":   func(r idwServer) string { return r.u },
	} {
		if v := w.best(b.recs, func(n string) string { return value(w.read.servers[n]) }); v != "" {
			out.set(obj, field, v)
		}
	}
	mem := w.best(b.recs, func(n string) string {
		if r := w.read.servers[n]; r.mem > 0 && idwSourceOf(n) == "src_b" {
			return fmt.Sprint(r.mem)
		}
		return ""
	})
	if mem != "" {
		out.set(obj, "total_memory_gib", mem)
	}
	var racks []string
	for _, n := range b.recs {
		if r := w.read.servers[n].rack; !slices.Contains(racks, r) {
			racks = append(racks, r)
		}
	}
	out.set(obj, "rack", racks...)
}

// observed is the KG the server holds.
func (w *idwWorld) observed(kg string) idwState {
	t := w.t
	t.Helper()
	ctx := context.Background()
	k, err := w.rd.st.GetKG(ctx, kg)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := w.rd.st.Snapshot(ctx, graph.ReadPoint{KG: k.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	records, _ := w.s.cvgRecords(t, kg)
	objects, err := cvgObjects(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	out, keys, racks := idwState{}, map[graph.ObjectID]string{}, map[graph.ObjectID]string{}
	for _, o := range objects {
		switch w.rd.typeName(o.TypeNo) {
		case "PhysicalServer":
			keys[o.ID] = "server " + o.ID.String()
		case "Cpu":
			keys[o.ID] = "cpu " + o.ID.String()
		default:
			racks[o.ID] = strings.Replace(o.Name, "R", "T", 1)
			continue
		}
		obj := keys[o.ID]
		under := slices.Clone(records[o.ID.String()])
		sort.Strings(under)
		out.set(obj, "records", strings.Join(under, " "))
		out.set(obj, "name", o.Name)
		for no, a := range o.Attrs {
			p, _ := w.rd.reg.PropertyByNo(no)
			if name := p.Property.Name; name != "name" && name != "primary_address" && name != "socket_id" {
				out.set(obj, name, fmt.Sprint(a.Value))
			}
		}
		idwIdentifiers(t, ctx, snap, out, obj, o.ID)
	}
	links, err := cvgLinkRows(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range links {
		lt, _ := w.rd.reg.LinkTypeByNo(l.TypeNo)
		switch obj := keys[l.Src]; lt.Name {
		case "MOUNTED_IN":
			out.set(obj, "rack", append(out[obj]["rack"], racks[l.Dst])...)
		case "PART_OF":
			out.set(obj, "part_of", append(out[obj]["part_of"], l.Dst.String())...)
		}
	}
	return out
}

func idwIdentifiers(t *testing.T, ctx context.Context, snap graph.Snapshot, out idwState, obj string, id graph.ObjectID) {
	t.Helper()
	lister, ok := snap.(graph.IdentifierLister)
	if !ok {
		t.Fatal("the store does not list identifiers")
	}
	list, err := lister.IdentifiersOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.SeqTo == 0 && r.Scheme == "is.bmc_mac" {
			out.set(obj, "bmc_mac "+r.Value, "yes")
		}
	}
}

// idwDiff says where the KG is not what is expected.
func idwDiff(want, got idwState) []string {
	var out []string
	for _, obj := range idwNames(got) {
		if want[obj] == nil {
			out = append(out, "the KG has "+obj+" "+fmt.Sprint(got[obj])+", which the model does not")
		}
	}
	owners := map[string]int{}
	for _, obj := range idwNames(want) {
		if got[obj] == nil {
			out = append(out, "the KG has no "+obj+" "+fmt.Sprint(want[obj]))
			continue
		}
		fields := map[string]bool{}
		for f := range want[obj] {
			fields[f] = true
		}
		for f := range got[obj] {
			fields[f] = true
		}
		for _, f := range idwNames(fields) {
			have := strings.Join(got[obj][f], "+")
			allowed := want[obj][f]
			if len(allowed) == 0 {
				allowed = []string{""}
			}
			if !slices.Contains(allowed, have) {
				out = append(out, fmt.Sprintf("%s: %s is %q, the model says %q", obj, f, have, strings.Join(allowed, " or ")))
			}
			if strings.HasPrefix(f, "bmc_mac ") && have != "" {
				owners[f]++
			}
		}
	}
	for f, n := range owners {
		if n > 1 {
			out = append(out, fmt.Sprintf("%d objects hold the identifier %s", n, f))
		}
	}
	return out
}

// busy says the server has work left that may still change a KG: a run or a turn that is not over, or a decision that is not applied.
func (w *idwWorld) busy() bool {
	w.t.Helper()
	count := func(query string) (n int) {
		if err := w.s.db.QueryRow(query).Scan(&n); err != nil {
			w.t.Fatal(err)
		}
		return n
	}
	if count(`SELECT count(*) FROM `+pgschema.TableSyncRun+` WHERE stage IN ('computing', 'applying', 'volatile', 'settling')`) > 0 {
		return true
	}
	// the tables of the earlier way of applying a decision: they go with it (ADR-0266 decision 11), and what takes its place is a turn of the line above
	var merges sql.NullString
	if err := w.s.db.QueryRow(`SELECT to_regclass('public.dup_merge')::text`).Scan(&merges); err != nil {
		w.t.Fatal(err)
	}
	return merges.Valid && count(`SELECT (SELECT count(*) FROM dup_merge WHERE (state = 'merged' AND moves IS NULL) OR NOT COALESCE(recomputed, false)) +
		(SELECT count(*) FROM dup_apply WHERE state IN ('applying', 'waiting_for_lease'))`) > 0
}

// settle waits until the KG is what the model says and the server is quiet, and fails the test with the differences if it does not come to be.
func (w *idwWorld) settle(what string) {
	w.t.Helper()
	w.settleIn("main", what, w.expected())
}

func (w *idwWorld) settleIn(kg, what string, want idwState) {
	w.t.Helper()
	deadline := time.After(*idwWait)
	for {
		diff := idwDiff(want, w.observed(kg))
		if len(diff) == 0 && !w.busy() {
			return
		}
		select {
		case <-deadline:
			w.t.Fatalf("%s: the KG %s is not what the rules of ADR-0266 give\n  %s", what, kg, strings.Join(diff, "\n  "))
		default:
		}
		w.wait()
	}
}

func (w *idwWorld) wait() { time.Sleep(100 * time.Millisecond) }
