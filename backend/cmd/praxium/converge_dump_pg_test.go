package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The dump of a KG that two KGs are compared by (ADR-0265): the live objects, their values, their identifiers, their links and the object each record stands under. An object is
// named by the records that stand under it, not by its id, and the times, the versions and the closed objects are left out.

type cvgReader struct {
	st  *pgstore.Store
	reg *model.Registry
}

func cvgOpen(t *testing.T, dsn string) *cvgReader {
	t.Helper()
	st, err := pgstore.Open(context.Background(), pgstore.Config{DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	return &cvgReader{st: st, reg: reg}
}

// cvgRecords are the records of a KG by the ref of the object they stand under ("" for none), with what each says it is. A record is named by its source and its key, which no
// two records of this world share (the numbers of the sources and the datasets differ between KGs).
func (s *splServer) cvgRecords(t *testing.T, kg string) (byObject map[string][]string, lines []string) {
	t.Helper()
	var id string
	var no int64
	if err := s.db.QueryRow(`SELECT kg_id, kg_no FROM kg_catalog WHERE name = $1`, kg).Scan(&id, &no); err != nil {
		t.Fatal(err)
	}
	schema := pgschema.SchemaName(no)
	rows, err := s.db.Query(`SELECT ss.source_id, r.key, r.role, r.state, COALESCE(o.ref, '') FROM `+pgschema.Qualified(schema, pgschema.TableRecordRef)+` r
		JOIN source_state ss ON ss.kg_id = $1 AND ss.src_no = r.src_no LEFT JOIN `+pgschema.Qualified(schema, pgschema.TableObject)+` o ON o.obj_no = r.target_no
		WHERE r.role IN (1, 4) ORDER BY 1, 2, 3`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	byObject = map[string][]string{}
	type rec struct {
		name, obj   string
		role, state int
	}
	var all []rec
	for rows.Next() {
		var src, key, obj string
		var role, state int
		if err := rows.Scan(&src, &key, &role, &state, &obj); err != nil {
			t.Fatal(err)
		}
		r := rec{name: src + "/" + key, obj: obj, role: role, state: state}
		all = append(all, r)
		if role == int(pgschema.RefRoleIdentity) && obj != "" {
			byObject[obj] = append(byObject[obj], r.name)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, r := range all {
		lines = append(lines, fmt.Sprintf("record %s role=%d state=%d under {%s}", r.name, r.role, r.state, strings.Join(byObject[r.obj], " ")))
	}
	return byObject, lines
}

// cvgDump is the dump of a KG as sorted lines.
func (s *splServer) cvgDump(t *testing.T, rd *cvgReader, kg string) []string {
	t.Helper()
	ctx := context.Background()
	k, err := rd.st.GetKG(ctx, kg)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := rd.st.Snapshot(ctx, graph.ReadPoint{KG: k.ID, Kind: graph.ReadLatest})
	if err != nil {
		t.Fatal(err)
	}
	records, lines := s.cvgRecords(t, kg)
	objects, err := cvgObjects(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	names := map[graph.ObjectID]string{}
	for _, o := range objects {
		names[o.ID] = "{" + strings.Join(records[o.ID.String()], " ") + "}"
		if len(records[o.ID.String()]) == 0 {
			names[o.ID] = "{no record: " + rd.typeName(o.TypeNo) + " " + o.Name + "}"
		}
	}
	for _, o := range objects {
		lines = append(lines, fmt.Sprintf("object %s type=%s name=%s refs=%v", names[o.ID], rd.typeName(o.TypeNo), o.Name, cvgSorted(o.SourceRefs)))
		lines = append(lines, rd.values("value of "+names[o.ID], o.Attrs)...)
		lines = append(lines, cvgIdentifiers(t, ctx, snap, o.ID, names[o.ID])...)
	}
	links, err := cvgLinkRows(ctx, snap)
	if err != nil {
		t.Fatal(err)
	}
	// the second parent of a key with two contexts, by the object: a deployment names its image first and its server second
	second := map[string]graph.ObjectID{}
	for _, l := range links {
		lt, _ := rd.reg.LinkTypeByNo(l.TypeNo)
		if lt.Name == "RUNS_ON" {
			second[l.Src.String()] = l.Dst
		}
		line := fmt.Sprintf("link %s %s -> %s %q", lt.Name, names[l.Src], names[l.Dst], l.Discriminator)
		lines = append(lines, fmt.Sprintf("%s grade=%v basis=%v refs=%v", line, l.Grade, l.Basis, cvgSorted(l.SourceRefs)))
		lines = append(lines, rd.values("value of "+line, l.Attrs)...)
	}
	lines = append(lines, s.cvgKept(t, kg, names, second)...)
	sort.Strings(lines)
	return lines
}

// cvgKept are the lines of what a KG keeps beside the graph: the problems of the records, the identifiers open on objects a merge closed, and the lines of the
// identification index of the live objects. The signature of a key with two contexts has the id of the second parent mixed in (ADR-0262), and a server keeps its id when its
// key changes while a KG built from nothing gives it the id of the new key: the mix of the parent the object is linked to is taken out, and the parent is named instead. A
// line mixed with any other parent still differs.
func (s *splServer) cvgKept(t *testing.T, kg string, names map[graph.ObjectID]string, second map[string]graph.ObjectID) []string {
	t.Helper()
	var id string
	var no int64
	if err := s.db.QueryRow(`SELECT kg_id, kg_no FROM kg_catalog WHERE name = $1`, kg).Scan(&id, &no); err != nil {
		t.Fatal(err)
	}
	schema := pgschema.SchemaName(no)
	of := func(table string) string { return pgschema.Qualified(schema, table) }
	var out []string
	add := func(query string, line func(a, b, c string) string, args ...any) {
		rows, err := s.db.Query(query, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var a, b, c string
			if err := rows.Scan(&a, &b, &c); err != nil {
				t.Fatal(err)
			}
			out = append(out, line(a, b, c))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	add(`SELECT ss.source_id, p.key, p.kind FROM `+of(pgschema.TableRecordProblem)+` p JOIN source_state ss ON ss.kg_id = $1 AND ss.src_no = p.src_no`,
		func(source, key, kind string) string { return "problem of " + source + "/" + key + ": " + kind }, id)
	add(`SELECT o.ref, i.value, '' FROM `+of(pgschema.TableObjectIdentifier)+` i JOIN `+of(pgschema.TableObject)+` o ON o.obj_no = i.obj_no WHERE i.seq_to IS NULL AND o.retired_seq IS NOT NULL
		AND (SELECT e.event_kind FROM `+of(pgschema.TableIdentityEvent)+` e WHERE e.retired_obj_no = o.obj_no ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) = 'merge'`,
		func(_, value, _ string) string { return "identifier open on an object a merge closed: " + value })
	// a line under a closed parent is what a merge keeps for its split: only a child that was there before the merge has one, and nothing is looked up under a closed object
	add(`SELECT o.ref, COALESCE(p.ref, ''), k.type_no || ' ' || encode(k.sig_hash, 'hex') FROM `+of(pgschema.TableObjectKey)+` k JOIN `+of(pgschema.TableObject)+` o ON o.obj_no = k.obj_no
		LEFT JOIN `+of(pgschema.TableObject)+` p ON p.obj_no = k.ctx_no WHERE o.retired_seq IS NULL AND p.retired_seq IS NULL`, func(obj, parent, key string) string {
		named := func(ref string) string {
			if ref == "" {
				return ""
			}
			oid, err := kernel.ParseID[graph.ObjectKind](ref)
			if err != nil {
				t.Fatal(err)
			}
			return names[oid]
		}
		under := named(parent)
		if other, ok := second[obj]; ok {
			typ, sig, _ := strings.Cut(key, " ")
			raw, err := hex.DecodeString(sig)
			if err != nil {
				t.Fatal(err)
			}
			key = typ + " " + hex.EncodeToString(graph.RekeyParent(raw, 2, other.String(), ""))
			under += " and " + names[other]
		}
		return "index " + key + " under " + under + " -> " + named(obj)
	})
	return out
}

func (rd *cvgReader) typeName(no int) string {
	ot, ok := rd.reg.ObjectTypeByNo(no)
	if !ok {
		return fmt.Sprint(no)
	}
	return ot.Name
}

func (rd *cvgReader) values(of string, attrs map[int]graph.Attr) []string {
	var out []string
	for no, a := range attrs {
		p, _ := rd.reg.PropertyByNo(no)
		out = append(out, fmt.Sprintf("%s: %s=%v from=%s grade=%v basis=%v", of, p.Property.Name, a.Value, a.SourceRef, a.Grade, a.Basis))
	}
	return out
}

func cvgSorted(in []string) []string {
	out := slices.Clone(in)
	sort.Strings(out)
	return out
}

func cvgObjects(ctx context.Context, snap graph.Snapshot) ([]graph.ObjectRow, error) {
	var out []graph.ObjectRow
	var after graph.ObjectID
	for {
		rows, err := snap.ScanObjects(ctx, after, 500)
		if err != nil || len(rows) == 0 {
			return out, err
		}
		out = append(out, rows...)
		after = rows[len(rows)-1].ID
	}
}

func cvgLinkRows(ctx context.Context, snap graph.Snapshot) ([]graph.LinkRow, error) {
	var out []graph.LinkRow
	var after graph.LinkID
	for {
		rows, err := snap.ScanLinks(ctx, after, 500)
		if err != nil || len(rows) == 0 {
			return out, err
		}
		out = append(out, rows...)
		after = rows[len(rows)-1].ID
	}
}

func cvgIdentifiers(t *testing.T, ctx context.Context, snap graph.Snapshot, id graph.ObjectID, name string) []string {
	t.Helper()
	lister, ok := snap.(graph.IdentifierLister)
	if !ok {
		t.Fatal("the store does not list identifiers")
	}
	list, err := lister.IdentifiersOf(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range list {
		if r.SeqTo == 0 {
			out = append(out, fmt.Sprintf("identifier of %s: %s=%s scope=%s", name, r.Scheme, r.Value, r.Scope))
		}
	}
	return out
}

// cvgDiff are the lines only one of the two dumps has: "-" for the KG that was kept up to date and "+" for the one built from nothing.
func cvgDiff(kept, built []string) []string {
	// a KG keeps the lines of the index of the values its records had before; every line a build from nothing has must be there
	said := map[string]bool{}
	for _, l := range built {
		said[l] = true
	}
	// the names of a link's records may be more on either side (cvgMoreRefs)
	built = cvgMoreRefs(built, cvgMoreRefs(kept, built))
	kept = slices.DeleteFunc(cvgMoreRefs(kept, built), func(l string) bool { return strings.HasPrefix(l, "index ") && !said[l] })
	count := map[string]int{}
	for _, l := range kept {
		count[l]++
	}
	for _, l := range built {
		count[l]--
	}
	var out []string
	for l, n := range count {
		for ; n > 0; n-- {
			out = append(out, "- kept:  "+l)
		}
		for ; n < 0; n++ {
			out = append(out, "+ built: "+l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][9:] < out[j][9:] })
	return out
}

// cvgMoreRefs writes a link of one dump as the other has it where the two differ only in records that the first names besides the other's, each a record that stands under
// an end of the link. A link names the record that made it: a merge of two objects gives the one link the records of both, a run does not write a link again for
// the records alone (its content is the same, in any run). Which of the two KGs names more depends on whether the two ends were one already when the records were read, in a
// build from nothing too: the server applies decisions while the sources are read (ADR-0265).
func cvgMoreRefs(kept, built []string) []string {
	said := map[string][]string{}
	for _, l := range built {
		if head, refs, ok := cvgLinkRefs(l); ok {
			said[head] = refs
		}
	}
	out := append([]string(nil), kept...)
	for i, l := range out {
		head, refs, ok := cvgLinkRefs(l)
		want, has := said[head]
		if !ok || !has {
			continue
		}
		more := len(want) > 0
		for _, w := range want {
			more = more && slices.Contains(refs, w)
		}
		for _, r := range refs {
			part := strings.Split(r, "/") // source/dataset/key
			more = more && (slices.Contains(want, r) || len(part) == 3 && strings.Contains(head, part[0]+"/"+part[2]))
		}
		if more {
			out[i] = head + " refs=[" + strings.Join(want, " ") + "]"
		}
	}
	return out
}

// cvgLinkRefs splits the line of a link into what it says of the link and the records it names.
func cvgLinkRefs(line string) (head string, refs []string, ok bool) {
	head, rest, found := strings.Cut(line, " refs=[")
	if !found || !strings.HasPrefix(line, "link ") {
		return "", nil, false
	}
	return head, strings.Fields(strings.TrimSuffix(rest, "]")), true
}
