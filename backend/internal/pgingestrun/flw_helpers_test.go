package pgingestrun

import (
	"context"
	"database/sql"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
	"testing"
	"time"
)

// flwTakeOver makes the leases of the run and of the KG run out, as the passing of time does when the server that held them is gone, and
// takes the run over by the server.
func flwTakeOver(v *pgingestrig.FlwServer, t *testing.T, no int64) ingest.RunLease {
	t.Helper()
	v.S.E.Expire(t, no)
	v.S.E.Exec(t, fmt.Sprintf(`UPDATE "s_%d".%s SET lease_until = now() - interval '1 second' WHERE lease_until IS NOT NULL`, v.S.Ref.KGNo, pgschema.TableLease))
	l, err := v.S.E.St.AcquireRun(v.S.E.Ctx, no, v.Owner, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// flwStage is the stage the record of a run says.
func flwStage(s *pgingestrig.RdfSetup, t *testing.T, no int64) ingest.RunStage {
	t.Helper()
	return ingest.RunStage(s.E.Text(t, `SELECT stage FROM sync_run WHERE run_no = $1`, no))
}

// flwGraph is the store of the KG with a hook on the renewal of the lease of the KG, which the runner does between two chunks of the apply
// and two intervals of the volatile values.
type flwGraph struct {
	*pgstore.Store
	renewed func()
}

func (g *flwGraph) RenewLease(ctx context.Context, l graph.Lease, ttl time.Duration, now time.Time) (graph.Lease, error) {
	g.renewed()
	return g.Store.RenewLease(ctx, l, ttl, now)
}

// flwGuard is a guard whose verdict is given, and which calls a hook first.
type flwGuard struct {
	verdict ingest.GuardVerdict
	called  func(ingest.RunReport)
}

func (g *flwGuard) Judge(_ context.Context, r ingest.RunReport) (ingest.GuardVerdict, error) {
	if g.called != nil {
		g.called(r)
	}
	return g.verdict, nil
}

// flwWatchAll sets the hook of the tests on the statements of every step that has one.
func flwWatchAll(st *pgingest.Store, seen pgingest.IdentObserver) {
	st.IdentSeen, st.RcpSeen, st.RclSeen, st.IsoSeen, st.DiffSeen, st.StlSeen = seen, seen, seen, seen, seen, seen
}

// flwCutAt is a hook that cancels the context at the n-th statement it is told (from 1), as a server that goes down.
func flwCutAt(n int, cancel context.CancelFunc) pgingest.IdentObserver {
	seen := 0
	return func(*sql.Tx, string, string, []any) {
		if seen++; seen == n {
			cancel()
		}
	}
}
