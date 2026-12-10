package queryexec

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// readableLook is how long one look at the head of a KG may take.
const readableLook = 5 * time.Second

// Readable says in which generation a KG is and through which change number it can be read now (the head row). It is the cheap look that a wait for a
// change number takes again and again, so it goes round the executor: it is not the read of a caller, so it writes no audit line, takes no share of an
// account and no place of the pool for long, and it reads no row of the KG. It takes a place of the lookups (ADR-0220), never one of the queries, and the
// callers that ask about the same KG at the same time share one look, so that a crowd of waiting callers is a look at a time and not a look each. A KG
// that is not there, or is being deleted, is an error of the reason not_found; a context that is over ends the look at once.
func (e *Executor) Readable(ctx context.Context, kgNo int64) (generation, through int64, err error) {
	if kgNo < 1 {
		return 0, 0, newError(ReasonNotFound, nil)
	}
	f := e.lanes.share(kgNo, func() (int64, int64, error) { return e.look(kgNo) })
	select {
	case <-f.done:
		return f.generation, f.got, f.err
	case <-ctx.Done():
		return 0, 0, newError(ReasonCancelled, ctx.Err())
	}
}

// look is one look at the head of a KG, in a place of the lookups and in a time of its own: the callers that share it come and go.
func (e *Executor) look(kgNo int64) (generation, through int64, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), readableLook)
	defer cancel()
	var closed bool
	err = e.lanes.lookup(ctx, func(ctx context.Context) error {
		return e.pool.Handle(pgconn.ReadPool).QueryRowContext(ctx, `SELECT h.generation, h.readable_through,
		EXISTS (SELECT 1 FROM kg_catalog c WHERE c.kg_no = $1 AND (c.kg_id IN (SELECT kg_id FROM kg_deleting) OR c.kg_id IN (SELECT kg_id FROM kg_making)))
		FROM `+pgschema.Qualified(pgschema.SchemaName(kgNo), pgschema.TableHead)+` h WHERE h.id = 1`, kgNo).Scan(&generation, &through, &closed)
	})
	var xe *Error
	switch {
	case err == nil && closed:
		return 0, 0, newError(ReasonNotFound, nil)
	case err == nil:
		return generation, through, nil
	case errors.As(err, &xe):
		return 0, 0, xe
	case errors.Is(err, sql.ErrNoRows):
		return 0, 0, newError(ReasonNotFound, err)
	}
	if state, _, _, ok := pgconn.ServerError(err); ok && (state == "3F000" || state == "42P01") {
		return 0, 0, newError(ReasonNotFound, err)
	}
	return 0, 0, e.failed(context.Background(), ctx, err)
}
