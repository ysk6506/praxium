package pgstore

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the evaluation of the redundancy groups and of the identity events in the query schema (ADR-0199). Their names start with
// Rdn. The world is the standard model with rows put in the tables by hand: groups of three kinds with members in several states.

type rdnWorld struct {
	*qscWorld
	reg  *model.Registry
	next int64
}

func rdnOpen(t *testing.T) *rdnWorld {
	t.Helper()
	st, admin := sxOpen(t)
	std, err := StandardModels(true)
	if err != nil {
		t.Fatal(err)
	}
	m, err := std(kernel.Hash{})
	if err != nil {
		t.Fatal(err)
	}
	rec, err := st.CreateStorageSchema(context.Background(), sxKG(t, 1), m)
	if err != nil {
		t.Fatal(err)
	}
	w := &rdnWorld{qscWorld: &qscWorld{st: st, admin: admin, no: rec.KGNo, schema: rec.Schema(), token: sxText(t, admin, `SELECT token FROM install_token`)}, reg: m.Registry}
	sxRun(t, admin, fmt.Sprintf(`INSERT INTO %s (id, state, hash_sum, input_digest, applied_seq, readable_through, history_floor) VALUES (1, 'serving', '\x00', '\x00', 9, 9, 0)`,
		pgschema.Qualified(w.schema, pgschema.TableHead)))
	return w
}

func (w *rdnWorld) typeNo(t *testing.T, name string) int {
	t.Helper()
	ot, ok := w.reg.ObjectTypeByName(name)
	if !ok {
		t.Fatalf("no type %s", name)
	}
	return ot.TypeNo
}

func (w *rdnWorld) attrNo(t *testing.T, typeName, attr string) int {
	t.Helper()
	ot, _ := w.reg.ObjectTypeByName(typeName)
	for _, p := range w.reg.EffectiveProperties(ot.ID) {
		if p.Name == attr {
			return p.AttrNo
		}
	}
	t.Fatalf("no attribute %s of %s", attr, typeName)
	return 0
}

// object puts an object of the type in the tables, with the attributes by number (entries as the document keeps them) and its state.
func (w *rdnWorld) object(t *testing.T, typeName, name, state string, minAlive any) int64 {
	t.Helper()
	w.next++
	no := w.next
	typeNo := w.typeNo(t, typeName)
	doc := "{}"
	if minAlive != nil {
		doc = fmt.Sprintf(`{"%d": {"v": %v, "g": "fact", "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "inv/groups/%s"}}`, w.attrNo(t, "RedundancyGroup", "min_alive"), minAlive, name)
	}
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, type_no, name, min_grade, seq_from) VALUES ($1::bigint, 'ref-'||$1::bigint::text, $2, $3, 0, 1)`,
		pgschema.Qualified(w.schema, pgschema.TableObject)), no, typeNo, name)
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'ref-'||$1::bigint::text, $2, 0, $3::jsonb, '\x00', '\x00', 1)`, pgschema.Qualified(w.schema, pgschema.TypeTable(typeNo))), no, name, doc)
	if state != "" {
		attr := w.attrNo(t, "PhysicalServer", "oper_state")
		sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (obj_no, type_no, %s, prov) VALUES ($1::bigint, $2, $3, $4::jsonb)`,
			pgschema.Qualified(w.schema, pgschema.TableObjectState), pgschema.QuoteIdent(pgschema.StateColumn(attr))), no, typeNo, state,
			fmt.Sprintf(`{"%d": {"g": "fact", "b": "observed", "t": "2026-01-02T00:00:00Z", "r": "mon/state/%s"}}`, attr, name))
	}
	return no
}

// group makes a group of the kind with the members in the given states, and returns its name.
func (w *rdnWorld) group(t *testing.T, kind, name string, minAlive any, states ...string) {
	t.Helper()
	g := w.object(t, kind, name, "", minAlive)
	member := w.linkTypeNo(t, "MEMBER_OF")
	for i, s := range states {
		m := w.object(t, "PhysicalServer", fmt.Sprintf("%s-m%d", name, i), s, nil)
		w.next++
		sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (link_no, ref, type_no, src, dst, grade, basis, content_hash, row_hash, seq_from)
			VALUES ($1::bigint, 'lref-'||$1::bigint::text, $2, $3, $4, 'fact', 'configured', '\x00', '\x00', 1)`, pgschema.Qualified(w.schema, pgschema.TableLink)), w.next, member, m, g)
	}
}

func (w *rdnWorld) linkTypeNo(t *testing.T, name string) int {
	t.Helper()
	lt, ok := w.reg.LinkTypeByName(name)
	if !ok {
		t.Fatalf("no link type %s", name)
	}
	return lt.LinkTypeNo
}

type rdnRow struct {
	members, alive, down, unknown int
	minAlive                      sql.NullInt64
	source, grade, status, facts  string
	spare                         sql.NullInt64
}

func (w *rdnWorld) rows(t *testing.T) map[string]rdnRow {
	t.Helper()
	out := map[string]rdnRow{}
	w.as(t, model.SensitivityOpen, false, func(tx *sql.Tx) {
		rows, err := tx.Query(`SELECT name, members, alive, down, unknown, min_alive, min_alive_source, min_alive_grade, spare, status, status_facts_only FROM redundancy_status`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var r rdnRow
			if err := rows.Scan(&name, &r.members, &r.alive, &r.down, &r.unknown, &r.minAlive, &r.source, &r.grade, &r.spare, &r.status, &r.facts); err != nil {
				t.Fatal(err)
			}
			out[name] = r
		}
	})
	return out
}

// [REQ-102] [REQ-432] [REQ-189]
func TestRdnGroupsAreJudgedOkFailedOrUnknownAndTheAssumedThresholdIsSaid(t *testing.T) {
	w := rdnOpen(t)
	// a pair that gives its threshold: 2 of 3 members are alive, so it is ok with a spare of 0
	w.group(t, "RedundancyGroup", "stated-edge", 2, "up", "up", "down")
	w.group(t, "RedundancyGroup", "stated-failed", 2, "up", "down", "down")
	w.group(t, "RedundancyGroup", "stated-unknown", 2, "up", "unknown", "down")
	// the default of the kind: a pair needs 1, a quorum group the majority of its members
	w.group(t, "HaPair", "pair-ok", nil, "up", "down")
	w.group(t, "HaPair", "pair-failed", nil, "down", "down")
	w.group(t, "QuorumGroup", "quorum-ok", nil, "up", "up", "down")
	w.group(t, "QuorumGroup", "quorum-edge", nil, "up", "down", "unknown")
	// a kind with no default and no threshold: judged only where every threshold gives the same answer
	w.group(t, "RedundancyGroup", "none-all-up", nil, "up", "degraded")
	w.group(t, "RedundancyGroup", "none-all-down", nil, "down", "down")
	w.group(t, "RedundancyGroup", "none-mixed", nil, "up", "down")
	w.group(t, "HaPair", "pair-empty", nil)
	got := w.rows(t)
	want := map[string]struct {
		status, facts, source, grade string
		min, spare                   int64 // -1 for empty
	}{
		"stated-edge":    {"ok", "ok", "stated", "fact", 2, 0},
		"stated-failed":  {"failed", "failed", "stated", "fact", 2, -1},
		"stated-unknown": {"unknown", "unknown", "stated", "fact", 2, -1},
		"pair-ok":        {"ok", "unknown", "default", "assumed", 1, 0},
		// with no member alive, every threshold of one or more gives failed, so facts-only says it too
		"pair-failed":   {"failed", "failed", "default", "assumed", 1, -1},
		"quorum-ok":     {"ok", "unknown", "default", "assumed", 2, 0},
		"quorum-edge":   {"unknown", "unknown", "default", "assumed", 2, -1},
		"none-all-up":   {"ok", "ok", "none", "unknown", -1, -1},
		"none-all-down": {"failed", "failed", "none", "unknown", -1, -1},
		"none-mixed":    {"unknown", "unknown", "none", "unknown", -1, -1},
		"pair-empty":    {"unknown", "unknown", "default", "assumed", 1, 1},
	}
	if len(got) != len(want) {
		t.Fatalf("%d groups, want %d: %v", len(got), len(want), got)
	}
	for name, w := range want {
		r, ok := got[name]
		if !ok {
			t.Errorf("%s is not judged", name)
			continue
		}
		if r.status != w.status || r.facts != w.facts || r.source != w.source || r.grade != w.grade {
			t.Errorf("%s: status %s facts-only %s source %s grade %s; want %s %s %s %s", name, r.status, r.facts, r.source, r.grade, w.status, w.facts, w.source, w.grade)
		}
		if w.min >= 0 && (!r.minAlive.Valid || r.minAlive.Int64 != w.min) || w.min < 0 && r.minAlive.Valid {
			t.Errorf("%s: min_alive %v, want %d", name, r.minAlive, w.min)
		}
	}
	// the numbers of one group, and the spare: a group with a spare of 0 is the one with no member to lose (REQ-189)
	if r := got["stated-edge"]; r.members != 3 || r.alive != 2 || r.down != 1 || r.unknown != 0 || !r.spare.Valid || r.spare.Int64 != 0 {
		t.Errorf("stated-edge: %+v", r)
	}
	w.as(t, model.SensitivityOpen, false, func(tx *sql.Tx) {
		names := qscStrings(t, tx, `SELECT name FROM redundancy_status WHERE status = 'ok' AND spare = 0 ORDER BY name`)
		if fmt.Sprint(names) != "[pair-ok quorum-ok stated-edge]" {
			t.Errorf("the groups with no spare: %v", names)
		}
	})
}

// [REQ-104]
func TestRdnIdentityEventsAreReadInOrder(t *testing.T) {
	w := rdnOpen(t)
	a := w.object(t, "PhysicalServer", "srv-a", "up", nil)
	b := w.object(t, "PhysicalServer", "srv-b", "up", nil)
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (change_seq, kind, source_id, apply_id, chunk_no, chunk_count, ingest_seq, attempt, applied_at, objects, links) VALUES (4, 'source_change', 'inv', 'run-1', 0, 1, 0, 0, '2026-01-03T00:00:00Z', 0, 0)`,
		pgschema.Qualified(w.schema, pgschema.TableChangeBatch)))
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (change_seq, ord, event_kind, retired_obj_no, into_obj_no, link_ref_map) VALUES (4, 0, 'merge', $1, $2, '[{"old":"l1","new":"l2"}]')`,
		pgschema.Qualified(w.schema, pgschema.TableIdentityEvent)), b, a)
	w.as(t, model.SensitivityOpen, false, func(tx *sql.Tx) {
		var seq, retired, survivor int64
		var kind, links string
		if err := tx.QueryRow(`SELECT change_seq, kind, retired, survivor, link_map::text FROM identity_event`).Scan(&seq, &kind, &retired, &survivor, &links); err != nil {
			t.Fatal(err)
		}
		if seq != 4 || kind != "merge" || retired != b || survivor != a || links != `[{"new": "l2", "old": "l1"}]` {
			t.Errorf("the event: %d %s %d %d %s", seq, kind, retired, survivor, links)
		}
	})
}
