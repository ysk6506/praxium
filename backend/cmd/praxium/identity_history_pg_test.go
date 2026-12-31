package main

import (
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What the tests read of the decisions and the merges of a KG: the identity history of the KG and the results of the decisions (ADR-0266).

// standingMerge is a merge of the identity history that stands: the last event of the absorbed object is this merge.
type standingMerge struct {
	survivor, absorbed, cause string
}

// standingMerges are the merges of a KG that stand, by the absorbed object. An old id that is told as another object (cause redirect) is not one.
func (s *splServer) standingMerges(t *testing.T, kg string) []standingMerge {
	t.Helper()
	var no int64
	if err := s.db.QueryRow(`SELECT kg_no FROM kg_catalog WHERE name = $1`, kg).Scan(&no); err != nil {
		t.Fatal(err)
	}
	object := pgschema.Qualified(pgschema.SchemaName(no), pgschema.TableObject)
	rows, err := s.db.Query(fmt.Sprintf(`SELECT i.ref, o.ref, COALESCE(l.cause, '') FROM %[1]s o CROSS JOIN LATERAL (SELECT e.event_kind, e.into_obj_no, e.cause FROM %[2]s e
		WHERE e.retired_obj_no = o.obj_no ORDER BY e.change_seq DESC, e.ord DESC LIMIT 1) l JOIN %[1]s i ON i.obj_no = l.into_obj_no
		WHERE l.event_kind = 'merge' AND l.cause IS DISTINCT FROM 'redirect' AND o.retired_seq IS NOT NULL ORDER BY o.ref`, object, pgschema.Qualified(pgschema.SchemaName(no), pgschema.TableIdentityEvent)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []standingMerge
	for rows.Next() {
		var m standingMerge
		if err := rows.Scan(&m.survivor, &m.absorbed, &m.cause); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// decisionsDue is how many pairs of a KG wait for the run that computes them.
func (s *splServer) decisionsDue(t *testing.T, kg string) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM dup_result r JOIN kg_catalog k USING (kg_id) WHERE k.name = $1 AND r.state = 'applying'`, kg).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// decisionsAgain has the decisions about an object computed again, as when the run that computed them was lost.
func (s *splServer) decisionsAgain(t *testing.T, kg, object string) {
	t.Helper()
	if _, err := s.db.Exec(`UPDATE dup_result r SET row_hash = '', state = 'applying' FROM kg_catalog k WHERE k.kg_id = r.kg_id AND k.name = $1 AND $2 IN (r.obj_a, r.obj_b)`, kg, object); err != nil {
		t.Fatal(err)
	}
}
