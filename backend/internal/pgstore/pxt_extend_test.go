package pgstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"strings"
	"sync"
	"testing"
)

// pxtSteps counts the transactions of a making or an adjustment by their step, and can stop the work at the n-th of them (1 is
// the first), as a server that dies there does: that transaction is rolled back.
type pxtSteps struct {
	mu     sync.Mutex
	counts map[string]int
	seen   int
	stopAt int
}

var errPxtStop = errors.New("the server died")

func (p *pxtSteps) pxtSeen(_ context.Context, step string, _ *sql.Tx) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen++
	if p.stopAt > 0 && p.seen == p.stopAt {
		return errPxtStop
	}
	if p.counts == nil {
		p.counts = map[string]int{}
	}
	p.counts[step]++
	return nil
}

// pxtWatch makes the store tell p its steps from now on.
func pxtWatch(st *Store, p *pxtSteps) { st.SchemaSeen = p.pxtSeen }

// pxtShape is the physical shape of a KG as one text, with its number taken out so that the shapes of two KGs compare: the
// relations of its storage schema with their kind, the record (generator, hashes, manifest, state), and for each query schema
// whether its mark is the one of the plan of the model m for the KG (the marks hold the number of the KG, so they are compared
// with the plan and not with another KG).
func pxtShape(t *testing.T, admin *sql.DB, kg graph.KGID, m SchemaModel) string {
	t.Helper()
	no := int64(sxInt(t, admin, `SELECT kg_no FROM kg_schema_state WHERE kg_id = $1`, kg.String()))
	rels := sxText(t, admin, `SELECT COALESCE(string_agg(c.relname || ':' || c.relkind::text, ',' ORDER BY c.relname), '')
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1`, pgschema.SchemaName(no))
	rec := sxText(t, admin, `SELECT generator_version || ' ' || registry_hash || ' ' || numbering_hash || ' ' || search_hash || ' ' || state || ' ' ||
		(manifest - 'kg_no')::text FROM kg_schema_state WHERE kg_id = $1`, kg.String())
	m.Token = sxText(t, admin, `SELECT token FROM install_token`)
	plan, err := buildPlan(m, no)
	noErr(t, "the plan", err)
	parts, err := queryParts(plan)
	noErr(t, "the query schemas of the plan", err)
	var marks []string
	for _, part := range parts {
		have := sxText(t, admin, `SELECT COALESCE((SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname = $1), '-')`, part.Name)
		marks = append(marks, fmt.Sprintf("%t", have == part.Mark))
	}
	return rels + "|" + rec + "|" + strings.Join(marks, ",")
}
