package ingest

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The operations that make a derived dataset (REQ-115, ADR-0196): what each makes of its inputs, that the rows do not depend on the order the rows
// came in, on the size of a page or on how many rows a spool holds in memory, and that every row of an input is accounted for.

const dvSource = `{"id":"src_dv","name":"dv","adapter":"file","datasets":[
 {"id":"ds_a","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"name"},{"name":"tags"},{"name":"rack"},{"name":"ts"}]},
 {"id":"ds_b","parser":"csv","natural_key":["id"],"columns":[{"name":"id"},{"name":"name"},{"name":"tags"},{"name":"rack"},{"name":"ts"}]},
 {"id":"ds_r","parser":"csv","natural_key":["rack"],"columns":[{"name":"rack"},{"name":"room"},{"name":"owner"}]},
 {"id":"ds_kv","parser":"csv","natural_key":["seq"],"columns":[{"name":"seq"},{"name":"id"},{"name":"attr"},{"name":"val"}]}
]}`

const dvFeed = `"feeds":[{"id":"f_rack","dataset":"ds_r","object_type":"Rack","creates_objects":true,"retires_objects":true,"basis":"declared",
 "attributes":[{"attribute":"name","column":"room"}],
 "identity":[{"key_name":"asset_tag","components":[{"property":"asset_tag","column":"rack"}],"priority":1}]}]`

func dvMapping(refinements string) string {
	return `{"refinements":[` + refinements + `],` + dvFeed + `}`
}

func dvPlan(t *testing.T, refinements string) *Plan {
	t.Helper()
	plan, err := sxCompile(t, dvSource, dvMapping(refinements), true)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return plan
}

// dvRun receives the texts and gives the rows of every dataset as the lines "key|cell|cell" by key, and the report.
func dvRun(t *testing.T, plan *Plan, texts sxTexts, in Intake) (map[string]map[string]string, IntakeReport) {
	t.Helper()
	mem := &sxMemory{}
	in.Reader, in.Sink, in.Plan = texts, mem, plan
	spools := &MemorySpools{}
	in.Spool = spools.Files()
	rep, err := in.Run(context.Background())
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	if left := spools.Left(); left != 0 {
		t.Fatalf("the receiving left %d pieces of its spools", left)
	}
	out := map[string]map[string]string{}
	for _, p := range mem.pages {
		if out[p.Dataset] == nil {
			out[p.Dataset] = map[string]string{}
		}
		for _, r := range p.Records {
			out[p.Dataset][strings.ReplaceAll(r.Key, keySep, "~")] = strings.Join(r.Fields, "|")
		}
	}
	return out, rep
}

func dvDerive(t *testing.T, rep IntakeReport, id string) *DeriveCount {
	t.Helper()
	for _, l := range rep.Datasets {
		if l.Dataset == id {
			if l.Derive == nil {
				t.Fatalf("%s has no count", id)
			}
			return l.Derive
		}
	}
	t.Fatalf("%s was not received: %+v", id, rep.Datasets)
	return nil
}

func dvWant(t *testing.T, got map[string]string, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Errorf("%d rows, want %d:\n got %v\nwant %v", len(got), len(want), got, want)
	}
	for k, w := range want {
		if g, ok := got[k]; !ok || g != w {
			t.Errorf("row %s = %q (%v), want %q", k, g, ok, w)
		}
	}
}

const dvHeaderA = "id,name,tags,rack,ts\n"

// [REQ-115]
func TestDerivedExpandRowsMakesARowOfEveryValueOfACell(t *testing.T) {
	plan := dvPlan(t, `{"id":"r_tag","input":"ds_a","ops":[{"op":"expand_rows","column":"tags","separator":";","into":["tag"]}]}`)
	texts := sxTexts{"ds_a": dvHeaderA + "a1,n1,x; y ;;x,rk1,1\na2,n2,,rk1,2\na3,n3,z,rk2,3\n", "ds_b": dvHeaderA, "ds_r": "rack,room,owner\nrk1,r1,o1\n", "ds_kv": "seq,id,attr,val\n"}
	rows, rep := dvRun(t, plan, texts, Intake{})
	dvWant(t, rows["r_tag-d"], map[string]string{
		"a1~x": "a1|n1|x; y ;;x|rk1|1|x",
		"a1~y": "a1|n1|x; y ;;x|rk1|1|y",
		"a3~z": "a3|n3|z|rk2|3|z",
	})
	c := dvDerive(t, rep, "r_tag-d")
	if c.Out != 3 || c.Inputs[0].In != 3 || c.Inputs[0].Through != 2 || c.Inputs[0].Dropped[DropNoValue] != 1 || !c.Balanced() {
		t.Fatalf("%+v", c)
	}
}

// [REQ-115]
func TestDerivedPivotGathersTheValuesOfAGroupIntoColumns(t *testing.T) {
	plan := dvPlan(t, `{"id":"r_wide","input":"ds_kv","ops":[{"op":"pivot","group_by":["id"],"pivot_column":"attr","value_column":"val","pivot_values":["cpu","mem"],"into":["cpu","memory"]}]}`)
	kv := "seq,id,attr,val\n1,h1,cpu,4\n2,h1,mem,16\n3,h2,cpu,8\n4,h2,disk,500\n5,h3,cpu,2\n6,h3,cpu,3\n"
	rows, rep := dvRun(t, plan, sxTexts{"ds_a": dvHeaderA, "ds_b": dvHeaderA, "ds_r": "rack,room,owner\n", "ds_kv": kv}, Intake{})
	dvWant(t, rows["r_wide-d"], map[string]string{"h1": "h1|4|16", "h2": "h2|8|", "h3": "h3|3|"})
	c := dvDerive(t, rep, "r_wide-d")
	if c.Out != 3 || c.Inputs[0].In != 6 || c.Inputs[0].Dropped[DropNotListed] != 1 || c.Inputs[0].Dropped[DropDuplicateCell] != 1 || !c.Balanced() {
		t.Fatalf("%+v", c)
	}
}

// [REQ-115]
func TestDerivedJoinTakesTheColumnsOfTheRowsTheOtherInputHas(t *testing.T) {
	inner := dvPlan(t, `{"id":"r_j","input":"ds_a","ops":[{"op":"join","with":"ds_r","on":[{"left":"rack","right":"rack"}],"columns":["room"],"rename":{"room":"where"}}]}`)
	texts := sxTexts{"ds_a": dvHeaderA + "a1,n1,,rk1,1\na2,n2,,rk9,2\na3,n3,,,3\na4,n4,,rk2,4\n", "ds_b": dvHeaderA, "ds_r": "rack,room,owner\nrk1,r1,o1\nrk2,r2,o2\nrk3,r3,o3\n", "ds_kv": "seq,id,attr,val\n"}
	rows, rep := dvRun(t, inner, texts, Intake{})
	dvWant(t, rows["r_j-d"], map[string]string{"a1~rk1": "a1|n1||rk1|1|r1", "a4~rk2": "a4|n4||rk2|4|r2"})
	c := dvDerive(t, rep, "r_j-d")
	if c.Out != 2 || !c.Balanced() || c.Inputs[0].Dropped[DropNoKey] != 1 || c.Inputs[0].Dropped[DropNoMatch] != 1 || c.Inputs[1].Dropped[DropNoMatch] != 1 {
		t.Fatalf("%+v", c)
	}
	left := dvPlan(t, `{"id":"r_j","input":"ds_a","ops":[{"op":"join","with":"ds_r","kind":"left","on":[{"left":"rack","right":"rack"}],"columns":["room"]}]}`)
	rows, rep = dvRun(t, left, texts, Intake{})
	if len(rows["r_j-d"]) != 4 || rows["r_j-d"]["a2~"] != "a2|n2||rk9|2|" || rows["r_j-d"]["a1~rk1"] != "a1|n1||rk1|1|r1" {
		t.Fatalf("%v", rows["r_j-d"])
	}
	if c := dvDerive(t, rep, "r_j-d"); c.Out != 4 || !c.Balanced() {
		t.Fatalf("%+v", c)
	}
}

// [REQ-115]
func TestDerivedUnionPutsTheInputsOneAfterTheOther(t *testing.T) {
	plan := dvPlan(t, `{"id":"r_all","input":"ds_a","ops":[{"op":"union","inputs":["ds_b"]}]}`)
	texts := sxTexts{"ds_a": dvHeaderA + "k1,n1,,rk1,1\nk2,n2,,rk1,2\n", "ds_b": dvHeaderA + "k1,m1,,rk2,3\n", "ds_r": "rack,room,owner\n", "ds_kv": "seq,id,attr,val\n"}
	rows, rep := dvRun(t, plan, texts, Intake{})
	dvWant(t, rows["r_all-d"], map[string]string{"0~k1": "k1|n1||rk1|1", "0~k2": "k2|n2||rk1|2", "1~k1": "k1|m1||rk2|3"})
	if c := dvDerive(t, rep, "r_all-d"); c.Out != 3 || !c.Balanced() || len(c.Inputs) != 2 {
		t.Fatalf("%+v", c)
	}
}

// [REQ-115]
func TestDerivedDedupeKeepsOneRowOfRowsThatAreTheSame(t *testing.T) {
	texts := sxTexts{"ds_a": dvHeaderA + "a1,n1,,rk1,2026-01-02\na2,n1,,rk2,2026-03-01\na3,n1,,rk3,2026-02-01\na4,n2,,rk4,2026-01-01\n", "ds_b": dvHeaderA, "ds_r": "rack,room,owner\n", "ds_kv": "seq,id,attr,val\n"}
	last := dvPlan(t, `{"id":"r_u","input":"ds_a","ops":[{"op":"dedupe","columns":["name"],"order_by":"ts"}]}`)
	rows, rep := dvRun(t, last, texts, Intake{})
	dvWant(t, rows["r_u-d"], map[string]string{"n1": "a2|n1||rk2|2026-03-01", "n2": "a4|n2||rk4|2026-01-01"})
	if c := dvDerive(t, rep, "r_u-d"); c.Out != 2 || c.Inputs[0].Dropped[DropDuplicate] != 2 || !c.Balanced() {
		t.Fatalf("%+v", c)
	}
	first := dvPlan(t, `{"id":"r_u","input":"ds_a","ops":[{"op":"dedupe","columns":["name"],"order_by":"ts","keep":"first"}]}`)
	rows, _ = dvRun(t, first, texts, Intake{})
	dvWant(t, rows["r_u-d"], map[string]string{"n1": "a1|n1||rk1|2026-01-02", "n2": "a4|n2||rk4|2026-01-01"})
}

// [REQ-115]
func TestDerivedOperationsFollowedByOthersAreOneRefinement(t *testing.T) {
	plan := dvPlan(t, `{"id":"r_tag","input":"ds_a","ops":[{"op":"expand_rows","column":"tags","separator":";","into":["tag"]},{"op":"filter","column":"tag","not_in":["y"]}]}`)
	rows, _ := dvRun(t, plan, sxTexts{"ds_a": dvHeaderA + "a1,n1,x;y,rk1,1\n", "ds_b": dvHeaderA, "ds_r": "rack,room,owner\n", "ds_kv": "seq,id,attr,val\n"}, Intake{})
	if len(rows["r_tag-d"]) != 2 {
		t.Fatalf("the derived dataset holds the rows the operation made, and the rest of the refinement reads them: %v", rows)
	}
	if plan.Mapping.Refinements[0].ID != "r_tag" || len(plan.refs) != 1 || plan.refs[0].Input != "r_tag-d" || len(plan.refs[0].Ops) != 1 {
		t.Fatalf("%+v", plan.refs)
	}
}

// [REQ-115]
func TestDerivedAnInputThatWasNotReadWholeMakesAnIncompleteDataset(t *testing.T) {
	plan := dvPlan(t, `{"id":"r_all","input":"ds_a","ops":[{"op":"union","inputs":["ds_b"]}]}`)
	texts := sxTexts{"ds_a": dvHeaderA + "k1,n1,,rk1,1\nk2,n2,,rk1,2\nk3,n3,,rk1,3\n", "ds_b": dvHeaderA + "k1,m1,,rk2,3\n", "ds_r": "rack,room,owner\n", "ds_kv": "seq,id,attr,val\n"}
	_, rep := dvRun(t, plan, texts, Intake{Options: PageOptions{MaxRows: 1}})
	for _, l := range rep.Datasets {
		if l.Dataset == "r_all-d" && !l.Complete {
			t.Fatalf("the inputs were whole: %+v", l)
		}
	}
	// the first input is cut by the limit of its rows
	_, rep = dvRun(t, plan, texts, Intake{Options: PageOptions{MaxDatasetRows: 2}})
	for _, l := range rep.Datasets {
		if l.Dataset == "r_all-d" {
			if l.Complete || l.Reason == "" {
				t.Fatalf("an input that was cut makes an incomplete dataset: %+v", l)
			}
			return
		}
	}
	t.Fatal("the derived dataset was not received")
}

// [REQ-115]
func TestDerivedTooManyRowsOfOneKeyEndTheDatasetAsIncompleteAndNotInMemory(t *testing.T) {
	plan := dvPlan(t, `{"id":"r_j","input":"ds_a","ops":[{"op":"join","with":"ds_b","on":[{"left":"rack","right":"rack"}],"columns":["name"],"rename":{"name":"other"}}]}`)
	var a, b strings.Builder
	a.WriteString(dvHeaderA)
	b.WriteString(dvHeaderA)
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, "b%02d,n,,rk1,1\n", i)
	}
	a.WriteString("a1,n,,rk1,1\n")
	texts := sxTexts{"ds_a": a.String(), "ds_b": b.String(), "ds_r": "rack,room,owner\n", "ds_kv": "seq,id,attr,val\n"}
	_, rep := dvRun(t, plan, texts, Intake{GroupRows: 10})
	for _, l := range rep.Datasets {
		if l.Dataset == "r_j-d" {
			if l.Complete || !strings.Contains(l.Reason, "more than 10 rows") {
				t.Fatalf("%+v", l)
			}
			return
		}
	}
	t.Fatal("the derived dataset was not received")
}

// [REQ-115]
func TestDerivedDefinitionsWithMistakesAreToldWhenCompiled(t *testing.T) {
	cases := []struct{ name, ref, want string }{
		{"not the first operation", `{"id":"r","input":"ds_a","ops":[{"op":"filter","column":"name","not_empty":true},{"op":"dedupe","columns":["name"]}]}`, "first operation"},
		{"no separator", `{"id":"r","input":"ds_a","ops":[{"op":"expand_rows","column":"tags"}]}`, "separator"},
		{"pivot without values", `{"id":"r","input":"ds_kv","ops":[{"op":"pivot","group_by":["id"],"pivot_column":"attr","value_column":"val"}]}`, "pivot needs the values"},
		{"join with nothing", `{"id":"r","input":"ds_a","ops":[{"op":"join","with":"nowhere","on":[{"left":"rack","right":"rack"}]}]}`, "nowhere"},
		{"join on a missing column", `{"id":"r","input":"ds_a","ops":[{"op":"join","with":"ds_r","on":[{"left":"rack","right":"zzz"}]}]}`, "zzz"},
		{"union of other columns", `{"id":"r","input":"ds_a","ops":[{"op":"union","inputs":["ds_r"]}]}`, "columns differ"},
		{"dedupe by nothing", `{"id":"r","input":"ds_a","ops":[{"op":"dedupe"}]}`, "columns"},
		{"keep of nowhere", `{"id":"r","input":"ds_a","ops":[{"op":"dedupe","columns":["name"],"keep":"middle"}]}`, "keep"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := sxCompile(t, dvSource, dvMapping(tt.ref), true)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("want %q in %v", tt.want, err)
			}
		})
	}
}

// A model of the operations over plain slices, to say what the rows of a derived dataset have to be.
type dvRow struct{ key, id, name, tags, rack, ts string }

func (r dvRow) cells() string { return strings.Join([]string{r.id, r.name, r.tags, r.rack, r.ts}, "|") }

func dvText(rows []dvRow) string {
	var b strings.Builder
	b.WriteString(dvHeaderA)
	for _, r := range rows {
		fmt.Fprintf(&b, "%s,%s,%s,%s,%s\n", r.id, r.name, r.tags, r.rack, r.ts)
	}
	return b.String()
}

// dvRnd is a small deterministic generator, so that a failing seed can be run again (the code outside the kernel reads no system randomness).
type dvRnd struct{ s uint64 }

func newDvRnd(seed int64) *dvRnd { return &dvRnd{s: uint64(seed)*0x9E3779B97F4A7C15 + 1} }

func (r *dvRnd) Intn(n int) int {
	r.s ^= r.s << 13
	r.s ^= r.s >> 7
	r.s ^= r.s << 17
	return int(r.s % uint64(n))
}

func (r *dvRnd) Shuffle(n int, swap func(i, j int)) {
	for i := n - 1; i > 0; i-- {
		swap(i, r.Intn(i+1))
	}
}

func dvRandom(rnd *dvRnd, prefix string, n int) []dvRow {
	var out []dvRow
	for i := 0; i < n; i++ {
		tags := ""
		for j := rnd.Intn(4); j > 0; j-- {
			tags += []string{"x", "y", " z ", "", "x"}[rnd.Intn(5)] + ";"
		}
		out = append(out, dvRow{id: fmt.Sprintf("%s%03d", prefix, i), name: fmt.Sprintf("n%d", rnd.Intn(6)), tags: strings.TrimSuffix(tags, ";"),
			rack: []string{"rk1", "rk2", "rk3", "", "rk9"}[rnd.Intn(5)], ts: fmt.Sprintf("2026-01-%02d", 1+rnd.Intn(5))})
	}
	return out
}

func dvLines(m map[string]string) []string {
	var out []string
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// [REQ-115]
// Whatever the order of the rows, the size of a page and the rows a spool keeps in memory are, a derived dataset has the rows the plain model gives, and
// every row of every input is counted as used or as dropped.
func TestDerivedRowsAreThoseOfTheModelWhateverTheOrderThePagesAndTheSpoolAre(t *testing.T) {
	refs := map[string]string{
		"expand": `{"id":"r_x","input":"ds_a","ops":[{"op":"expand_rows","column":"tags","separator":";","into":["tag"]}]}`,
		"join":   `{"id":"r_x","input":"ds_a","ops":[{"op":"join","with":"ds_r","on":[{"left":"rack","right":"rack"}],"columns":["room"]}]}`,
		"left":   `{"id":"r_x","input":"ds_a","ops":[{"op":"join","with":"ds_r","kind":"left","on":[{"left":"rack","right":"rack"}],"columns":["room"]}]}`,
		"union":  `{"id":"r_x","input":"ds_a","ops":[{"op":"union","inputs":["ds_b"]}]}`,
		"dedupe": `{"id":"r_x","input":"ds_a","ops":[{"op":"dedupe","columns":["name","rack"],"order_by":"ts"}]}`,
	}
	for name, ref := range refs {
		t.Run(name, func(t *testing.T) {
			plan := dvPlan(t, ref)
			for seed := int64(1); seed <= 8; seed++ {
				rnd := newDvRnd(seed)
				a, b := dvRandom(rnd, "a", 40+rnd.Intn(40)), dvRandom(rnd, "b", 20+rnd.Intn(20))
				racks := "rack,room,owner\nrk1,r1,o\nrk2,r2,o\nrk4,r4,o\n"
				want := dvModel(name, a, b)
				var first []string
				for variant := 0; variant < 4; variant++ {
					aa, bb := slices.Clone(a), slices.Clone(b)
					in := Intake{}
					switch variant {
					case 1:
						rnd.Shuffle(len(aa), func(i, j int) { aa[i], aa[j] = aa[j], aa[i] })
						rnd.Shuffle(len(bb), func(i, j int) { bb[i], bb[j] = bb[j], bb[i] })
					case 2:
						in = Intake{SpoolRows: 3, SpoolBytes: 200, Options: PageOptions{MaxRows: 7}}
					case 3:
						in = Intake{SpoolRows: 1, Options: PageOptions{MaxRows: 1}}
						slices.Reverse(aa)
					}
					rows, rep := dvRun(t, plan, sxTexts{"ds_a": dvText(aa), "ds_b": dvText(bb), "ds_r": racks, "ds_kv": "seq,id,attr,val\n"}, in)
					got := dvLines(rows["r_x-d"])
					if variant == 0 {
						first = got
						if !slices.Equal(got, want) {
							t.Fatalf("seed %d: %d rows, the model has %d\n got %v\nwant %v", seed, len(got), len(want), got, want)
						}
					} else if !slices.Equal(got, first) {
						t.Fatalf("seed %d variant %d: the rows differ from the first run's", seed, variant)
					}
					c := dvDerive(t, rep, "r_x-d")
					if !c.Balanced() || c.Out != len(got) {
						t.Fatalf("seed %d variant %d: %+v with %d rows", seed, variant, c, len(got))
					}
				}
			}
		})
	}
}

func dvModel(op string, a, b []dvRow) []string {
	out := map[string]string{}
	rooms := map[string]string{"rk1": "r1", "rk2": "r2", "rk4": "r4"}
	switch op {
	case "expand":
		for _, r := range a {
			seen := map[string]bool{}
			for _, v := range strings.Split(r.tags, ";") {
				if v = strings.TrimSpace(v); v != "" && !seen[v] {
					seen[v] = true
					out[r.id+"~"+v] = r.cells() + "|" + v
				}
			}
		}
	case "join", "left":
		for _, r := range a {
			if room, ok := rooms[r.rack]; ok && r.rack != "" {
				out[r.id+"~"+r.rack] = r.cells() + "|" + room
			} else if op == "left" {
				out[r.id+"~"] = r.cells() + "|"
			}
		}
	case "union":
		for _, r := range a {
			out["0~"+r.id] = r.cells()
		}
		for _, r := range b {
			out["1~"+r.id] = r.cells()
		}
	case "dedupe":
		best := map[string]dvRow{}
		for _, r := range a {
			k := r.name + "~" + r.rack
			if cur, ok := best[k]; !ok || r.ts > cur.ts || (r.ts == cur.ts && r.id > cur.id) {
				best[k] = r
			}
		}
		for k, r := range best {
			out[k] = r.cells()
		}
	}
	return dvLines(out)
}
