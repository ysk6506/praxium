package pgstore

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The test of the allotment_status view (ADR-0243 C7): what was allotted against what was ordered, received, installed, limited and used.
// The world is the standard model with rows put in the tables by hand, as in the tests of the redundancy groups.

// put puts an object of the type in the tables with the attributes by name (the values as the document keeps them).
func (w *rdnWorld) put(t *testing.T, typeName, name string, attrs map[string]any) int64 {
	t.Helper()
	w.next++
	no := w.next
	typeNo := w.typeNo(t, typeName)
	doc := "{"
	sep := ""
	for attr, v := range attrs {
		val := fmt.Sprint(v)
		if _, ok := v.(string); ok {
			val = `"` + val + `"`
		}
		doc += fmt.Sprintf(`%s"%d": {"v": %s, "g": "fact", "b": "configured", "t": "2026-01-01T00:00:00Z", "r": "inv/plan/%s"}`, sep, w.attrNo(t, typeName, attr), val, name)
		sep = ","
	}
	doc += "}"
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, type_no, name, min_grade, seq_from) VALUES ($1::bigint, 'ref-'||$1::bigint::text, $2, $3, 0, 1)`,
		pgschema.Qualified(w.schema, pgschema.TableObject)), no, typeNo, name)
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (obj_no, ref, name, min_grade, doc, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'ref-'||$1::bigint::text, $2, 0, $3::jsonb, '\x00', '\x00', 1)`, pgschema.Qualified(w.schema, pgschema.TypeTable(typeNo))), no, name, doc)
	return no
}

func (w *rdnWorld) join(t *testing.T, link string, src, dst int64) {
	t.Helper()
	w.next++
	sxRun(t, w.admin, fmt.Sprintf(`INSERT INTO %s (link_no, ref, type_no, src, dst, grade, basis, content_hash, row_hash, seq_from)
		VALUES ($1::bigint, 'lref-'||$1::bigint::text, $2, $3, $4, 'fact', 'configured', '\x00', '\x00', 1)`, pgschema.Qualified(w.schema, pgschema.TableLink)), w.next, w.linkTypeNo(t, link), src, dst)
}

// [REQ-1556]
// The view that computes where each allotment stands.
func TestPlanAllotmentStatusSaysWhereEachAllotmentStands(t *testing.T) {
	w := rdnOpen(t)
	allot := func(name string, quantity int) int64 {
		return w.put(t, "CapacityAllotment", name, map[string]any{"resource_kind": "gpu", "quantity": quantity})
	}
	order := func(name string, ordered, received int, al int64) int64 {
		po := w.put(t, "PurchaseOrder", name, map[string]any{"quantity_ordered": ordered, "quantity_received": received})
		w.join(t, "FULFILLS", po, al)
		return po
	}
	// installed: the server arrived for the order and two of its GPUs are parts of it
	a1 := allot("a-install", 4)
	po1 := order("po-1", 4, 4, a1)
	srv := w.put(t, "PhysicalServer", "plan-srv", nil)
	w.join(t, "FULFILLS", srv, po1)
	for i := 0; i < 2; i++ {
		g := w.put(t, "Accelerator", fmt.Sprintf("plan-g%d", i), nil)
		w.join(t, "PART_OF", g, srv)
	}
	a2 := allot("a-receipt", 2)
	order("po-2", 2, 1, a2)
	allot("a-none", 3)
	// ready: the GPU itself arrived for the order
	a4 := allot("a-ready", 1)
	po4 := order("po-4", 1, 1, a4)
	g := w.put(t, "Accelerator", "plan-g9", nil)
	w.join(t, "FULFILLS", g, po4)
	// the limit that enforces an allotment, and the hours used by the project it applies to
	proj := w.put(t, "Project", "plan-proj", nil)
	w.join(t, "APPLIES_TO", a1, proj)
	lim := w.put(t, "UsageLimit", "plan-limit", map[string]any{"resource_kind": "gpu", "amount": 8})
	w.join(t, "ENFORCES", lim, a1)
	sum := w.put(t, "UsageSummary", "plan-usage", map[string]any{"resource_kind": "gpu_hour", "amount_used": 12})
	w.join(t, "APPLIES_TO", sum, proj)

	type row struct {
		allotted, ordered, received, installed, limit, used int
		status                                              string
	}
	got := map[string]row{}
	w.as(t, model.SensitivityConfidential, false, func(tx *sql.Tx) {
		rows, err := tx.Query(`SELECT name, allotted, ordered, received, installed_gpus, limit_total, used_gpu_hours, status FROM allotment_status`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var r row
			if err := rows.Scan(&name, &r.allotted, &r.ordered, &r.received, &r.installed, &r.limit, &r.used, &r.status); err != nil {
				t.Fatal(err)
			}
			got[name] = r
		}
	})
	want := map[string]row{
		"a-install": {4, 4, 4, 2, 8, 12, pgschema.AllotmentAwaitingInstall},
		"a-receipt": {2, 2, 1, 0, 0, 0, pgschema.AllotmentAwaitingReceipt},
		"a-none":    {3, 0, 0, 0, 0, 0, pgschema.AllotmentNotOrdered},
		"a-ready":   {1, 1, 1, 1, 0, 0, pgschema.AllotmentReady},
	}
	if len(got) != len(want) {
		t.Fatalf("%d allotments, want %d: %v", len(got), len(want), got)
	}
	for name, r := range want {
		if got[name] != r {
			t.Errorf("%s: %+v, want %+v", name, got[name], r)
		}
	}
}
