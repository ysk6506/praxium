package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

const assignTablesSQL = `
CREATE TABLE a_group (round_no int, label bigint, ord int, sig bytea, ref text COLLATE "C", PRIMARY KEY (round_no, label));
CREATE INDEX ON a_group (ref);
CREATE TABLE a_gkey (round_no int, label bigint, ord int, sig bytea, ref text COLLATE "C", first boolean, unnamed boolean NOT NULL DEFAULT false);
CREATE INDEX ON a_gkey (round_no, ref);
CREATE TABLE a_grec (round_no int, label bigint, rid bigint, feed_no int, cur text COLLATE "C", before text COLLATE "C", kept boolean);
CREATE INDEX ON a_grec (round_no, label, cur);
CREATE TABLE a_ban (round_no int, label bigint, ref text COLLATE "C", PRIMARY KEY (round_no, label, ref));
CREATE TABLE a_cand (round_no int, rank smallint, label bigint, ref text COLLATE "C", from_seq bigint, PRIMARY KEY (round_no, rank, label, ref));
CREATE INDEX ON a_cand (round_no, rank, ref);
CREATE TABLE a_gmem (rid bigint, feed_no int, ref text COLLATE "C", before text COLLATE "C", PRIMARY KEY (rid, feed_no));
CREATE TABLE a_obj (ref text COLLATE "C" PRIMARY KEY, seq_from bigint, retired_seq bigint)`

// assignCase is one random input of the computing of the groups: a few keys, records that give some of them and remember an object, objects, and decisions.
type assignCase struct {
	records []ingest.GroupRecord
	rows    []ingest.GroupDecision
	objects map[string]ingest.GroupObject
}

// below is a number in [0, n).
func below(rnd kernel.Rng, n int) int { return int(rnd.Uint64() % uint64(n)) }

// shuffled are the numbers 0 to n-1 in a random order.
func shuffled(rnd kernel.Rng, n int) []int {
	out := make([]int, n)
	for i := range out {
		j := below(rnd, i+1)
		out[i], out[j] = out[j], i
	}
	return out
}

func randomAssignCase(rnd kernel.Rng) assignCase {
	methods := []string{"serial", "uuid", "mac"}
	var keys []ingest.GroupKey
	var ids []string
	for i := range 8 {
		m := below(rnd, len(methods))
		keys = append(keys, ingest.GroupKey{Sig: ingest.KeyHash{byte(i + 1)}, Ord: m, Stage: m, Method: methods[m], Strong: m < 2, Natural: "k" + strconv.Itoa(i)})
		ids = append(ids, "k"+strconv.Itoa(i))
	}
	ids = append(ids, "x0", "x1", "x2")
	// what the records remember is of a few ids, so that groups contend for them; how many ids are objects differs from case to case
	few, made := []string{ids[below(rnd, len(ids))], ids[below(rnd, len(ids))], "x0", "x1"}, below(rnd, 5)
	some := func() string {
		if below(rnd, 5) == 0 {
			return ""
		}
		return few[below(rnd, len(few))]
	}
	c := assignCase{objects: map[string]ingest.GroupObject{}}
	for _, id := range ids {
		if below(rnd, 4) < made || slices.Contains(few, id) && below(rnd, 2) == 0 {
			c.objects[id] = ingest.GroupObject{From: int64(below(rnd, 6)), Open: below(rnd, 4) > 0}
		}
	}
	for i := range 2 + below(rnd, 12) {
		r := ingest.GroupRecord{ID: fmt.Sprintf("r%02d", i), Current: some(), Kept: below(rnd, 4) > 0}
		if below(rnd, 2) == 0 {
			r.Before = some()
		}
		for range 1 + below(rnd, 2) {
			r.Keys = append(r.Keys, keys[below(rnd, len(keys))])
		}
		c.records = append(c.records, r)
	}
	for range below(rnd, 3) {
		a, b := below(rnd, len(ids)), below(rnd, len(ids))
		if a == b {
			continue
		}
		side := func(i int) ingest.GroupSide {
			return ingest.GroupSide{ID: ids[i], Keys: []ingest.KeyHash{keys[below(rnd, len(keys))].Sig}}
		}
		c.rows = append(c.rows, ingest.GroupDecision{Sides: [2]ingest.GroupSide{side(a), side(b)}, Same: below(rnd, 2) == 0, Survivor: ids[a]})
	}
	return c
}

// lines are the rows of a table of the assignment, as arrays of texts, one for each column.
type lines [][]*string

func (l *lines) add(vals ...any) {
	if len(*l) == 0 {
		*l = make(lines, len(vals))
	}
	for i, v := range vals {
		s := fmt.Sprint(v)
		p := &s
		if s == "" {
			p = nil
		}
		(*l)[i] = append((*l)[i], p)
	}
}

func insertLines(t *testing.T, tx *sql.Tx, table string, types []string, l lines) {
	t.Helper()
	if len(l) == 0 {
		return
	}
	var cols string
	var args []any
	for i, typ := range types {
		if i > 0 {
			cols += ", "
		}
		cols += "$" + strconv.Itoa(i+1) + "::text::" + typ + "[]"
		items := make([]string, len(l[i]))
		for j, p := range l[i] {
			items[j] = "NULL"
			if p != nil {
				items[j] = `"` + *p + `"`
			}
		}
		args = append(args, "{"+joinComma(items)+"}")
	}
	if _, err := tx.ExecContext(t.Context(), "INSERT INTO "+table+" SELECT * FROM unnest("+cols+")", args...); err != nil {
		t.Fatal(err)
	}
}

func joinComma(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ","
		}
		out += s
	}
	return out
}

// loadAssignCase puts a case into the tables: the groups ComputeGroups makes of it, under labels that say nothing of their order.
func loadAssignCase(t *testing.T, tx *sql.Tx, a assigner, c assignCase, res ingest.GroupResult, labels []int) {
	t.Helper()
	if _, err := tx.ExecContext(t.Context(), "DELETE FROM a_group; DELETE FROM a_gkey; DELETE FROM a_grec; DELETE FROM a_ban; DELETE FROM a_cand; DELETE FROM a_gmem; DELETE FROM a_obj"); err != nil {
		t.Fatal(err)
	}
	byID := map[string]ingest.GroupRecord{}
	for _, r := range c.records {
		byID[r.ID] = r
	}
	var groups, gkeys, grecs, objects, bans, roots lines
	for id, o := range c.objects {
		closed := ""
		if !o.Open {
			closed = "99"
		}
		objects.add(id, o.From, closed)
	}
	marks := ingest.DecisionMarks(c.records, c.rows, c.objects)
	for i, g := range res.Groups {
		label := labels[i]
		groups.add(1, label, g.Keys[0].Ord, `\\x`+fmt.Sprintf("%x", g.Keys[0].Sig), "")
		for _, k := range g.Keys {
			gkeys.add(1, label, k.Ord, `\\x`+fmt.Sprintf("%x", k.Sig), k.Natural, marks[i].HasFirst && marks[i].First == k.Sig)
		}
		for _, id := range g.Records {
			r := byID[id]
			rid, err := strconv.Atoi(id[1:])
			if err != nil {
				t.Fatal(err)
			}
			grecs.add(1, label, rid, 0, r.Current, r.Before, r.Kept)
		}
		for _, id := range marks[i].Banned {
			bans.add(label, id)
		}
		for _, id := range marks[i].Roots {
			roots.add(label, id)
		}
	}
	insertLines(t, tx, "a_obj", []string{"text", "bigint", "bigint"}, objects)
	insertLines(t, tx, "a_group", []string{"int", "bigint", "int", "bytea", "text"}, groups)
	insertLines(t, tx, "a_gkey", []string{"int", "bigint", "int", "bytea", "text", "boolean"}, gkeys)
	insertLines(t, tx, "a_grec", []string{"int", "bigint", "bigint", "int", "text", "text", "boolean"}, grecs)
	for _, put := range []struct {
		query string
		l     lines
	}{{bansSQL, bans}, {rootsSQL, roots}} {
		if len(put.l) == 0 {
			continue
		}
		col := func(i int) string {
			out := make([]string, len(put.l[i]))
			for j, p := range put.l[i] {
				out[j] = *p
			}
			return textArray(out)
		}
		if _, err := tx.ExecContext(t.Context(), a.q(put.query), col(0), col(1)); err != nil {
			t.Fatal(err)
		}
	}
}

func readStrings(t *testing.T, tx *sql.Tx, query string) []string {
	t.Helper()
	rows, err := tx.QueryContext(t.Context(), query)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// The ids the database gives the groups, rank by rank and a page of the groups at a time, and what it keeps of the records, are those of ingest.ComputeGroups for the
// same input (ADR-0266 decision 3).
//
// [REQ-2051]
func TestIdnTheIDsOfTheGroupsGivenByTheDatabaseAreThoseOfTheRules(t *testing.T) {
	pgiParallel(t)
	db, err := sql.Open("postgres", pgconn.NewMigratedTestDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), assignTablesSQL); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	rnd := kernel.NewSeededRng(1)
	for n := range 400 {
		c := randomAssignCase(rnd)
		res := ingest.ComputeGroups(c.records, c.rows, c.objects)
		labels := shuffled(rnd, len(res.Groups))
		a := assigner{tx: tx, names: assignNames{"a_group", "a_gkey", "a_grec", "a_ban", "a_cand", "a_gmem", "a_obj"}, round: 1, size: 1 + below(rnd, 3)}
		loadAssignCase(t, tx, a, c, res, labels)
		if err := a.assign(t.Context()); err != nil {
			t.Fatal(err)
		}
		var wantIDs, wantKept []string
		for i, g := range res.Groups {
			wantIDs = append(wantIDs, fmt.Sprintf("%02d %s", labels[i], g.ID))
			for _, id := range g.Records {
				m := res.Memory[id]
				wantKept = append(wantKept, fmt.Sprintf("%s %s %s", id[1:], m.Current, m.Before))
			}
		}
		slices.Sort(wantIDs)
		slices.Sort(wantKept)
		gotIDs := readStrings(t, tx, "SELECT lpad(label::text, 2, '0') || ' ' || COALESCE(ref, '') FROM a_group ORDER BY 1")
		gotKept := readStrings(t, tx, "SELECT lpad(rid::text, 2, '0') || ' ' || COALESCE(ref, '') || ' ' || COALESCE(before, '') FROM a_gmem ORDER BY 1")
		if !slices.Equal(gotIDs, wantIDs) || !slices.Equal(gotKept, wantKept) {
			t.Fatalf("case %d (%+v): ids %q want %q, kept %q want %q", n, c, gotIDs, wantIDs, gotKept, wantKept)
		}
	}
}
