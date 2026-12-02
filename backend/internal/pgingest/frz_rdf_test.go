package pgingest

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The comparison with the raw records, held to what the old pipeline gave for the same captures (TestRdfTheComparisonGivesTheRawRecords…,
// ADR-0102 decision 3), frozen: after every step, the raw records of each dataset (their content, hash, fate and the step that opened
// them), the waits by kind (runs and first time), the counts of the comparison and the objects that are alive.

// frzRdfFrozen is, after each step of rdfParitySteps, the digest of the lines frzRdfLines gives, as the old pipeline gave them.
var frzRdfFrozen = []string{"795af999ee609077/12", "1ec2a36ce3256461/15", "6f5747d10e9cff4b/16", "ff6bb00183e905ff/16", "904eb19193f7a992/15",
	"7e381799dfe1251b/14", "c0083690e1340b42/16", "5ebf68fc7d494a4f/17", "829a0502b35878a2/16", "6295af325af7d7e0/14", "52dfe8a3eed8c788/13",
	"686c5e9e12a66c54/13", "e21bae0a4d360208/10", "d06a9f4653559dee/11", "e1cec25646978c7c/11", "2b2d9726ee82ecb3/10", "ea0b750fc14d3a81/9",
	"e3fb9da39a7ca03a/13", "4952e450bbe76210/15", "1e72fb5a80bf090d/16", "12ade17a6ed5cdbc/11", "ef619130ba9de074/12", "a5cb8b50b72dff68/11",
	"885d478b0e12c171/12", "937d7865958e9a27/9"}

// frzRdf is the new side of the comparison of a table of steps: the setup, the runs of the steps by number and the objects the comparison
// leaves alive (a model of them, as rdfTrack keeps it).
type frzRdf struct {
	s      *rdfSetup
	size   int
	runNos []int64
	alive  map[string]bool
}

// frzRdfStepOn receives the step the way the receiving does, runs the comparison at the time of the step, does what the cleaning will and
// gives the lines the step is held by.
func (p *frzRdf) frzRdfStepOn(t *testing.T, st rdfStep) []string {
	t.Helper()
	s := p.s
	at := rdfT0.Add(time.Duration(st.hour) * time.Hour)
	texts := pgiTexts{}
	for _, ds := range []string{"ds_racks", "ds_pods"} {
		if rows := st.rdfRows(ds); rows != nil {
			texts[ds] = rdfCSV(rows)
		}
	}
	l := s.e.open(t, s.kg, s.plan.Source.ID, "server-a")
	if _, err := s.e.st.Receive(s.e.ctx, l, ingest.Intake{Reader: texts, Plan: s.plan}); err != nil {
		t.Fatal(err)
	}
	for _, ds := range []string{"ds_racks", "ds_pods"} {
		if st.rdfCut(ds) {
			s.e.exec(t, `UPDATE sync_run SET counts = jsonb_set(counts, '{receive,datasets}', (SELECT jsonb_agg(CASE WHEN d->>'dataset' = $2 THEN d || '{"coverage":"incomplete","complete":false}' ELSE d END)
				FROM jsonb_array_elements(counts->'receive'->'datasets') d)) WHERE run_no = $1`, l.No, ds)
		}
	}
	p.runNos = append(p.runNos, l.No)
	start := ingest.RawDiffStart{Now: at, BucketRows: p.size}
	for _, d := range s.plan.Source.Datasets {
		start.Datasets = append(start.Datasets, ingest.RawDiffDataset{Dataset: d.ID, Retire: d.Deletion == ingest.DeletionAbsentInFull})
	}
	rep := s.rdfRun(t, l, start)
	p.frzRdfTrack(st, s.rdfRecords(t), s.rdfCalcWaits(t))
	s.rdfSettle(t, l)
	var lines []string
	for _, ds := range []string{"ds_racks", "ds_pods"} {
		lines = append(lines, p.frzRdfRaw(t, ds)...)
		lines = append(lines, p.frzRdfWaits(t, ds)...)
		var c ingest.RawDiffCounts
		for _, x := range rep.Counts {
			if x.Dataset == ds {
				c = x
			}
		}
		lines = append(lines, frzRdfCount(ds, c.Added, c.Modified, c.Unchanged, c.Deleted, c.Unseen))
	}
	return append(lines, p.frzRdfAlive())
}

// frzRdfTrack is rdfTrack: a shown row that is not filtered makes its object, a record a rule filters keeps the object that is there until
// the wait is up, and a record that is closed takes its object away.
func (p *frzRdf) frzRdfTrack(st rdfStep, recs []rdfRecord, waits []rdfWaitOut) {
	for _, ds := range []string{"ds_racks", "ds_pods"} {
		if st.rdfRows(ds) == nil || st.rdfCut(ds) {
			continue
		}
		for _, row := range st.rdfRows(ds) {
			if f := strings.Split(row, "/"); f[1] == "on" {
				p.alive[ds+"/"+f[0]] = true
			}
		}
		for _, w := range waits {
			if w.Dataset == ds && w.Kind == pgschema.WaitFiltered && w.Expired {
				p.alive[ds+"/"+w.Key] = false
			}
		}
		for _, r := range recs {
			if r.Dataset == ds && r.Why == pgschema.CalcWhyClosed {
				p.alive[ds+"/"+r.Key] = false
			}
		}
	}
}

// frzRdfRawLine is a raw record as the old test held it, with the step that opened it.
func frzRdfRawLine(ds, key, asset, name, flagNote, hash string, fate int16, step int) string {
	return fmt.Sprintf("raw %s %s %s|%s|%s|%s|fate %d|opened at step %d", ds, key, asset, name, flagNote, hash, fate, step)
}

// frzRdfRaw is the lines of the raw records of a dataset.
func (p *frzRdf) frzRdfRaw(t *testing.T, ds string) []string {
	t.Helper()
	s := p.s
	rows, err := s.e.admin.QueryContext(s.e.ctx, fmt.Sprintf(`SELECT key, array_to_string(fields, '|'), encode(raw_hash, 'hex'), fate, opened_seq FROM %s WHERE dataset_no = $1 ORDER BY key`,
		pgiTable(s.ref, pgschema.TableRawRecord)), s.rdfNo(ds))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var k, fields, hash string
		var fate int16
		var opened int64
		if err := rows.Scan(&k, &fields, &hash, &fate, &opened); err != nil {
			t.Fatal(err)
		}
		step := -1
		for i, no := range p.runNos {
			if no == opened {
				step = i
			}
		}
		f := strings.Split(fields, "|")
		out = append(out, frzRdfRawLine(ds, k, f[0], f[1], f[2]+"/"+f[3], hash, fate, step))
	}
	return out
}

// frzRdfWaitLine is a wait as the old test held it.
func frzRdfWaitLine(ds string, kind int16, key string, runs int, first string) string {
	return fmt.Sprintf("wait %s %d %s %d@%s", ds, kind, key, runs, first)
}

// frzRdfWaits is the lines of the waits of a dataset, of both kinds.
func (p *frzRdf) frzRdfWaits(t *testing.T, ds string) []string {
	t.Helper()
	s := p.s
	ws, err := s.e.admin.QueryContext(s.e.ctx, fmt.Sprintf(`SELECT key, kind, runs, first_at FROM "s_%d".record_wait WHERE dataset_no = $1 AND kind IN ($2, $3)`, s.ref.KGNo),
		s.rdfNo(ds), pgschema.WaitUnseen, pgschema.WaitFiltered)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ws.Close() }()
	var out []string
	for ws.Next() {
		var k string
		var kind int16
		var runs int
		var first time.Time
		if err := ws.Scan(&k, &kind, &runs, &first); err != nil {
			t.Fatal(err)
		}
		out = append(out, frzRdfWaitLine(ds, kind, k, runs, first.UTC().Format(time.RFC3339)))
	}
	return out
}

// frzRdfCount is the counts of the comparison of a dataset as the old test held them.
func frzRdfCount(ds string, added, modified, unchanged, deleted, unseen int) string {
	return fmt.Sprintf("count %s added=%d modified=%d unchanged=%d deleted=%d unseen=%d", ds, added, modified, unchanged, deleted, unseen)
}

// frzRdfAlive is the line of the names of the objects the comparison leaves alive.
func (p *frzRdf) frzRdfAlive() string {
	var names []string
	for key, ok := range p.alive {
		if ok {
			names = append(names, "n-"+key[strings.Index(key, "/")+1:])
		}
	}
	return frzRdfAliveLine(names)
}

// frzRdfAliveLine is the line of the names of objects that are alive, sorted.
func frzRdfAliveLine(names []string) string {
	sort.Strings(names)
	return "alive " + strings.Join(names, ",")
}

// [REQ-784] [REQ-997]
func TestFrzRdfTheComparisonGivesTheRawRecordsTheWaitsTheCountsAndTheLiveObjectsTheOldPipelineGaveAsFrozen(t *testing.T) {
	steps := rdfParitySteps()
	if len(frzRdfFrozen) != len(steps) {
		t.Fatalf("%d steps are frozen for %d steps", len(frzRdfFrozen), len(steps))
	}
	// the table is run in one bucket and in buckets of one row, which must give the same as the old pipeline each
	for _, size := range []int{0, 1} {
		p := &frzRdf{s: rdfNew(t, pgiPlan(t, rdfParitySource, rdfParityMapping)), size: size, alive: map[string]bool{}}
		for n, st := range steps {
			lines := p.frzRdfStepOn(t, st)
			if d := frzDigest(lines); d != frzRdfFrozen[n] {
				sort.Strings(lines)
				t.Errorf("size %d step %d: %s, the old pipeline gave %s:\n%s", size, n, d, frzRdfFrozen[n], strings.Join(lines, "\n"))
			}
		}
	}
}
