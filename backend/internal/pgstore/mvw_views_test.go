package pgstore

import (
	"database/sql"
	"sort"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The views of the standard model are there for every grade and read empty on a KG with nothing in it (ADR-0261). Every helper they add starts with mvw.

// mvwNames are the names of the views and the functions a caller of the grade finds in the schemas of its search path.
func mvwNames(t *testing.T, tx *sql.Tx) map[string]bool {
	t.Helper()
	names := qscStrings(t, tx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'v' AND n.nspname = ANY (current_schemas(false))
		UNION SELECT p.proname FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = ANY (current_schemas(false))`)
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

// mvwDescribed are the views that tell what the model is or what happened to the KG, which have rows on a KG that was only made.
var mvwDescribed = []string{"model_type", "model_attribute", "model_link_type", "model_link_rule", "kg_version", "change"}

func mvwIsDescribed(name string) bool {
	for _, d := range mvwDescribed {
		if d == name {
			return true
		}
	}
	return false
}

// [REQ-1975] [REQ-1977]
// The standard model on a KG that has no object and no link: a caller of every grade, in the usual set of schemas and in the set of a large apply, finds the
// same views and functions as the caller of the highest grade, and every view that is not a description of the model reads with no error and no row. The
// views are the ones the documents name (object, link, attribute, identifier, redundancy_status, identity_event, allotment_status, value_change) and the view
// of every type and every link type.
func TestMvwEveryViewOfTheStandardModelIsThereForEveryGradeAndReadsEmptyOnAFreshKG(t *testing.T) {
	w := rdnOpen(t)
	var top map[string]bool
	w.as(t, model.SensitivityConfidential, false, func(tx *sql.Tx) { top = mvwNames(t, tx) })
	for _, name := range []string{"object", "link", "attribute", "identifier", "redundancy_status", "identity_event", "allotment_status", "value_change", "physical_server", "mounted_in"} {
		if !top[name] {
			t.Errorf("the highest grade has no %s", name)
		}
	}
	for _, grade := range pgschema.QueryGrades() {
		for _, watermark := range []bool{false, true} {
			w.as(t, grade, watermark, func(tx *sql.Tx) {
				names := mvwNames(t, tx)
				var missing []string
				for n := range top {
					if !names[n] {
						missing = append(missing, n)
					}
				}
				sort.Strings(missing)
				if len(missing) > 0 {
					t.Errorf("grade %s, watermark %v: no %s, which the highest grade has", grade, watermark, strings.Join(missing, ", "))
				}
				if watermark {
					return
				}
				for _, n := range qscStrings(t, tx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE c.relkind = 'v' AND n.nspname = ANY (current_schemas(false)) ORDER BY 1`) {
					if mvwIsDescribed(n) {
						continue
					}
					if _, err := tx.Exec("SAVEPOINT mvw"); err != nil {
						t.Fatal(err)
					}
					var rows int
					if err := tx.QueryRow(`SELECT count(*) FROM "` + n + `"`).Scan(&rows); err != nil {
						t.Errorf("grade %s: reading %s: %v", grade, n, err)
						_, _ = tx.Exec("ROLLBACK TO SAVEPOINT mvw")
					} else if rows != 0 {
						t.Errorf("grade %s: %s has %d rows on a KG with nothing in it", grade, n, rows)
					}
				}
			})
		}
	}
}

// mvwAllotmentWorld puts one allotment with an order that arrived, a limit that enforces it and a usage summary of the project it applies to.
func mvwAllotmentWorld(t *testing.T) *rdnWorld {
	t.Helper()
	w := rdnOpen(t)
	al := w.put(t, "CapacityAllotment", "a-1", map[string]any{"resource_kind": "gpu", "quantity": 4})
	po := w.put(t, "PurchaseOrder", "po-1", map[string]any{"quantity_ordered": 4, "quantity_received": 3})
	w.join(t, "FULFILLS", po, al)
	proj := w.put(t, "Project", "proj-1", nil)
	w.join(t, "APPLIES_TO", al, proj)
	lim := w.put(t, "UsageLimit", "lim-1", map[string]any{"resource_kind": "gpu", "amount": 8})
	w.join(t, "ENFORCES", lim, al)
	sum := w.put(t, "UsageSummary", "use-1", map[string]any{"resource_kind": "gpu_hour", "amount_used": 12})
	w.join(t, "APPLIES_TO", sum, proj)
	return w
}

// [REQ-1976]
// A view that is worked out from properties of a higher grade is there for the lower grade without the column that would show them: allotment_status for the
// open grade has no used_gpu_hours (the hours are a restricted property), and every other column is worked out as it is for the grade above. The grade that
// sees the property has the column.
func TestMvwAViewWorkedOutFromAHigherGradeLeavesOutTheColumnAndNotTheView(t *testing.T) {
	w := mvwAllotmentWorld(t)
	w.as(t, model.SensitivityOpen, false, func(tx *sql.Tx) {
		var name, status string
		var allotted, ordered, received, limit int
		if err := tx.QueryRow(`SELECT name, allotted, ordered, received, limit_total, status FROM allotment_status`).Scan(&name, &allotted, &ordered, &received, &limit, &status); err != nil {
			t.Fatalf("the open grade reads allotment_status: %v", err)
		}
		if name != "a-1" || allotted != 4 || ordered != 4 || received != 3 || limit != 8 || status != pgschema.AllotmentAwaitingReceipt {
			t.Errorf("the open grade reads %s %d %d %d %d %s", name, allotted, ordered, received, limit, status)
		}
		if _, err := tx.Exec("SAVEPOINT mvw"); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`SELECT used_gpu_hours FROM allotment_status`); err == nil || !strings.Contains(err.Error(), "used_gpu_hours") {
			t.Errorf("the open grade reads the hours of a restricted property: %v", err)
		}
	})
	w.as(t, model.SensitivityRestricted, false, func(tx *sql.Tx) {
		var hours int
		if err := tx.QueryRow(`SELECT used_gpu_hours FROM allotment_status`).Scan(&hours); err != nil || hours != 12 {
			t.Errorf("the restricted grade reads %d hours: %v", hours, err)
		}
	})
}
