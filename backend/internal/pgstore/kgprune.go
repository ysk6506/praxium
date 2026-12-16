package pgstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The retention of the history of a KG (ADR-0240): the old versions of its objects and links, and the records of its changes, are deleted by age, up to a
// change number that the head calls history_floor (and the light changes up to light_floor of kg_maintenance). A round raises the floors in one short transaction,
// and then deletes what is under them in small batches, a transaction each. Nothing reads, writes or reverts a row under a floor (the reads refuse the number,
// a restore refuses it, a write makes rows above the head), so the deleting takes no lock that an apply waits for.

// PrunePolicy is how long the history is kept. A period of 0 keeps it for ever: the floor does not move.
type PrunePolicy struct {
	// History is how long the old versions and the records of change are kept (the floor of the history).
	History time.Duration
	// Light is how long the light changes, and the changes that wrote values alone, are kept (the floor of the light changes).
	Light time.Duration
	// Pause is how long a round waits between two batches, so that it does not take the disk of the applies.
	Pause time.Duration
	// Batch is how many rows one transaction deletes (0: the size the table has, pruneBatch or pruneHistBatch), and Batches how many transactions a round makes on
	// one table (0: pruneBatches). The tests make them small.
	Batch, Batches int
}

// PruneResult is what a round did to one KG.
type PruneResult struct {
	// History and Light are the floors after the round.
	History, Light int64
	// Raised says that a floor moved in this round.
	Raised bool
	// Waited says why the floors did not move although the time was due: an apply, a restore or a lease was in the way.
	Waited bool
	// Removed is the number of rows deleted, by table.
	Removed map[string]int64
	// More says that the round stopped at its limit of batches with rows left that are due.
	More bool
	// Gone says that the KG was deleted while the round was at it.
	Gone bool
}

// sizeFor is how many rows a transaction deletes from the table of a step.
func (p PrunePolicy) sizeFor(step pruneStep) int {
	if p.Batch > 0 {
		return p.Batch
	}
	return step.batch
}

// batches is how many transactions a round makes on one table.
func (p PrunePolicy) batches() int {
	if p.Batches > 0 {
		return p.Batches
	}
	return pruneBatches
}

// Total is the number of rows deleted.
func (r PruneResult) Total() int64 {
	var n int64
	for _, c := range r.Removed {
		n += c
	}
	return n
}

const (
	// pruneBatch is how many rows one transaction deletes, and pruneHistBatch how many of the rows that hold a document.
	pruneBatch     = 10000
	pruneHistBatch = 2000
	// pruneBatches is how many batches of one table a round does: 500 of them are five million rows.
	pruneBatches = 500
	// pruneVacuumRows is how many rows deleted from a table make the round clean it (the autovacuum does the rest).
	pruneVacuumRows = 100000
)

// pruneStep is the deleting of one table: the rows that a floor makes due, found by the leading columns of the key.
type pruneStep struct {
	// name is what the step is told by in the counts, table the table it deletes from.
	name, table string
	// where and order are the condition on $1 (the floor) and the column the rows are read in.
	where, order string
	batch        int
	light        bool
}

func pruneSteps() []pruneStep {
	return []pruneStep{
		{pgschema.TableLightChange, pgschema.TableLightChange, "change_seq <= $1", "change_seq", pruneBatch, true},
		{pgschema.TableChangeBatch + "_values", pgschema.TableChangeBatch, "change_seq <= $1 AND objects = 0 AND links = 0", "change_seq", pruneBatch, true},
		{pgschema.TableObjectHist, pgschema.TableObjectHist, "seq_to <= $1", "seq_to", pruneHistBatch, false},
		{pgschema.TableLinkHist, pgschema.TableLinkHist, "seq_to <= $1", "seq_to", pruneHistBatch, false},
		{pgschema.TableChangeEntry, pgschema.TableChangeEntry, "change_seq <= $1", "change_seq", pruneBatch, false},
		{pgschema.TableChangeBatch, pgschema.TableChangeBatch, "change_seq <= $1", "change_seq", pruneBatch, false},
		{pgschema.TableIdentityEvent, pgschema.TableIdentityEvent, "change_seq <= $1", "change_seq", pruneBatch, false},
		{pgschema.TableObjectIdentifier, pgschema.TableObjectIdentifier, "seq_to IS NOT NULL AND seq_to <= $1", "seq_to", pruneBatch, false},
	}
}

// PruneHistory does one round of the retention on a KG. It never fails an apply or a read: a floor that cannot be raised now (an apply, a restore or a lease is in
// the way) is raised in a later round, and a batch that fails ends the round with the error and leaves the rows under the floor for the next one.
func (s *Store) PruneHistory(ctx context.Context, kg graph.KGID, pol PrunePolicy, now time.Time) (PruneResult, error) {
	res := PruneResult{Removed: map[string]int64{}}
	a, err := s.opened(ctx, kg, forWrite)
	if err != nil {
		return res, err
	}
	if err = s.raiseFloors(ctx, a, pol, now, &res); err != nil {
		return s.endRound(ctx, a, res, err, now)
	}
	err = s.deleteUnderFloors(ctx, a, pol, &res)
	return s.endRound(ctx, a, res, err, now)
}

// endRound keeps what the round did, and gives the error the round ends with: a KG that was deleted is not one.
func (s *Store) endRound(ctx context.Context, a *kgAccess, res PruneResult, err error, now time.Time) (PruneResult, error) {
	if err != nil && kgDeleted(err) {
		res.Gone = true
		return res, nil
	}
	if kerr := s.keepRound(context.WithoutCancel(ctx), a, res, err, now); kerr != nil && err == nil {
		err = kerr
	}
	if err != nil && kgDeleted(err) {
		res.Gone, err = true, nil
	}
	return res, err
}

// kgDeleted says that an error is that the schema or a row of a KG is not there any more.
func kgDeleted(err error) bool {
	if kernel.CodeOf(err) == graph.CodeKGNotFound {
		return true
	}
	state, _, _, ok := pgconn.ServerError(err)
	return ok && (state == "3F000" || state == "42P01" || state == "23503")
}

// floors are the two numbers the retention keeps: the floor of the history and the floor of the light changes.
type floors struct{ history, light int64 }

// raiseFloors moves the floors up to the time the policy says. It is one transaction that holds the head as an apply does, and it moves nothing while an apply
// is half done, a restore or an abandon is under way, or a lease is alive.
func (s *Store) raiseFloors(ctx context.Context, a *kgAccess, pol PrunePolicy, now time.Time, res *PruneResult) error {
	return a.sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT set_config('lock_timeout', '2000', true)`); err != nil {
			return dbErr(err, "limit the wait for the head")
		}
		cur, err := loadKGHeadRaw(ctx, tx, a, true)
		if err != nil {
			return err
		}
		light, floorAt, err := maintenanceOf(ctx, tx, a)
		if err != nil {
			return err
		}
		have := floors{cur.floor, light}
		res.History, res.Light = have.history, have.light
		want, err := s.targets(ctx, tx, a, have, cur.head.ReadableThrough, pol.cutoffs(now))
		if err != nil || want == have {
			return err
		}
		busy, err := s.inTheWay(ctx, tx, a, cur, now)
		if err != nil {
			return err
		}
		if busy {
			res.Waited = true
			return nil
		}
		return s.writeFloors(ctx, tx, a, want, floorAt, res)
	})
}

// inTheWay says that an apply is half done, a restore or an abandon is under way, or the lease of the applier is alive: the floors wait.
func (s *Store) inTheWay(ctx context.Context, tx *sql.Tx, a *kgAccess, cur kgHeadRow, now time.Time) (bool, error) {
	lease, err := s.loadLease(ctx, tx, a, lockShare, now)
	if err != nil {
		return false, err
	}
	return cur.head.Open() || cur.work != workNone || lease.alive, nil
}

// writeFloors writes the floors that are asked for: the floor of the history into the head and, with the floor of the light changes and the time the floor of the
// history was applied at, into kg_maintenance, in the transaction that holds the head. res has the floors as they were, and has them as they are after.
func (s *Store) writeFloors(ctx context.Context, tx *sql.Tx, a *kgAccess, want floors, floorAt time.Time, res *PruneResult) error {
	if want.history > res.History {
		at, err := floorTime(ctx, tx, a, want.history)
		if err != nil {
			return err
		}
		if !at.IsZero() {
			floorAt = at
		}
		if _, err := tx.ExecContext(ctx, a.sub(`UPDATE @ SET history_floor = $1 WHERE id = 1`, pgschema.TableHead), want.history); err != nil {
			return dbErr(err, "raise the floor of the history")
		}
		res.History, res.Raised = want.history, true
	}
	if want.light > res.Light {
		res.Light, res.Raised = want.light, true
	}
	if !res.Raised {
		return nil
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO kg_maintenance (kg_id, light_floor, history_floor_at) VALUES ($1, $2, $3)
		ON CONFLICT (kg_id) DO UPDATE SET light_floor = EXCLUDED.light_floor, history_floor_at = EXCLUDED.history_floor_at`, a.id.String(), res.Light, nullTime(floorAt))
	return dbErr(err, "keep the floors")
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return pgTime(t)
}

// cutoffs are the times the floors are to be at: a change applied before one is old. A zero time keeps the floor where it is.
type cutoffs struct{ history, light time.Time }

// cutoffs is the cutoffs a policy asks for at a time.
func (p PrunePolicy) cutoffs(now time.Time) cutoffs {
	var c cutoffs
	if p.History > 0 {
		c.history = now.Add(-p.History)
	}
	if p.Light > 0 {
		c.light = now.Add(-p.Light)
	}
	return c
}

// targets are the floors the cutoffs ask for: the number before the first change that is not older than the cutoff, or the end of what can be read when every
// change is older. A floor never goes down and never goes above readable_through.
func (s *Store) targets(ctx context.Context, tx *sql.Tx, a *kgAccess, have floors, readable int64, cut cutoffs) (floors, error) {
	want := have
	var err error
	if !cut.history.IsZero() {
		if want.history, err = s.floorFor(ctx, tx, a, have.history, readable, cut.history); err != nil {
			return have, err
		}
	}
	if !cut.light.IsZero() {
		if want.light, err = s.floorFor(ctx, tx, a, have.light, readable, cut.light); err != nil {
			return have, err
		}
	}
	return want, nil
}

// floorFor is the floor the cutoff asks for: the last change that is kept and older than the cutoff, and the number from if no change is. The changes are applied
// in the order of their numbers, so the first batch that is not old ends the old ones, and the search starts at the floor it is at. When every change is old the
// floor is the end of what can be read. The batches of the changes of values alone are deleted earlier than the history is (the light changes are kept for days),
// so the floor is the last batch that is there and not the number before the first that is not old: a change that has no batch any more is not taken for an old one.
func (s *Store) floorFor(ctx context.Context, tx *sql.Tx, a *kgAccess, from, readable int64, cutoff time.Time) (int64, error) {
	batches := a.t(pgschema.TableChangeBatch)
	var first int64
	err := tx.QueryRowContext(ctx, `SELECT change_seq FROM `+batches+` WHERE change_seq > $1 AND change_seq <= $2 AND applied_at >= $3 ORDER BY change_seq LIMIT 1`,
		from, readable, pgTime(cutoff)).Scan(&first)
	switch {
	case isNoRows(err):
		return max(from, readable), nil
	case err != nil:
		return 0, dbErr(err, "find the floor of the history")
	}
	var last sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT max(change_seq) FROM `+batches+` WHERE change_seq > $1 AND change_seq < $2`, from, first).Scan(&last); err != nil {
		return 0, dbErr(err, "find the last change that is old")
	}
	return max(from, last.Int64), nil
}

// floorTime is when the change of a floor was applied: the last batch at or under it, or the first above it when the batches under it are gone.
func floorTime(ctx context.Context, tx *sql.Tx, a *kgAccess, floor int64) (time.Time, error) {
	var at sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT applied_at FROM `+a.t(pgschema.TableChangeBatch)+` WHERE change_seq <= $1 ORDER BY change_seq DESC LIMIT 1),
		(SELECT applied_at FROM `+a.t(pgschema.TableChangeBatch)+` WHERE change_seq > $1 ORDER BY change_seq LIMIT 1))`, floor).Scan(&at)
	if err != nil {
		return time.Time{}, dbErr(err, "read the time of the floor")
	}
	return at.Time, nil
}

// deleteUnderFloors deletes what is under the floors, table by table, in batches. Every table is read in the order of the leading column of its key.
func (s *Store) deleteUnderFloors(ctx context.Context, a *kgAccess, pol PrunePolicy, res *PruneResult) error {
	var vacuum []string
	defer func() {
		if len(vacuum) > 0 {
			if err := s.tidyStatement(context.WithoutCancel(ctx), a, joinNames(vacuum)); err != nil {
				s.tidy.failed.Add(1)
			}
		}
	}()
	for _, step := range pruneSteps() {
		floor := res.History
		if step.light {
			floor = res.Light
		}
		if floor <= 0 {
			continue
		}
		table := a.t(step.table)
		query := `DELETE FROM ` + table + ` WHERE ctid = ANY(ARRAY(SELECT ctid FROM ` + table + ` WHERE ` + step.where + ` ORDER BY ` + step.order + ` LIMIT $2))`
		n, more, err := s.deleteBatches(ctx, a, query, floor, pol.sizeFor(step), pol)
		res.Removed[step.name] += n
		res.More = res.More || more
		if n >= pruneVacuumRows {
			vacuum = append(vacuum, table)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func joinNames(names []string) string {
	out := ""
	for i, n := range names {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out
}

// deleteBatches runs a statement that deletes at most limit rows, a transaction each, until it deletes fewer or the round is at its limit of batches.
func (s *Store) deleteBatches(ctx context.Context, a *kgAccess, query string, floor int64, limit int, pol PrunePolicy) (int64, bool, error) {
	var total int64
	for i := 0; i < pol.batches(); i++ {
		if err := ctx.Err(); err != nil {
			return total, false, kernel.Wrap(kernel.CodeInternal, err, "the retention of the history was stopped")
		}
		var n int64
		err := a.sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
			r, err := tx.ExecContext(ctx, query, floor, limit)
			if err != nil {
				return dbErr(err, "delete rows under the floor of the history")
			}
			n, err = r.RowsAffected()
			return err
		})
		if err != nil {
			return total, false, err
		}
		total += n
		if n < int64(limit) {
			return total, false, nil
		}
		if pol.Pause > 0 {
			select {
			case <-time.After(pol.Pause):
			case <-ctx.Done():
			}
		}
	}
	return total, true, nil
}

// keepRound keeps in kg_maintenance what the round did: when it ran, whether it went through and why not, and what it deleted.
func (s *Store) keepRound(ctx context.Context, a *kgAccess, res PruneResult, cause error, now time.Time) error {
	removed, err := marshal(res.Removed)
	if err != nil {
		return err
	}
	var failed any
	if cause != nil {
		failed = causeText(cause)
	}
	return a.sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO kg_maintenance (kg_id, light_floor, last_started_at, last_finished_at, last_ok_at, last_error, removed, removed_total)
			VALUES ($1, $2, $3, now(), CASE WHEN $4::text IS NULL THEN now() END, $4, $5::jsonb, $6)
			ON CONFLICT (kg_id) DO UPDATE SET last_started_at = EXCLUDED.last_started_at, last_finished_at = EXCLUDED.last_finished_at,
				last_ok_at = COALESCE(EXCLUDED.last_ok_at, kg_maintenance.last_ok_at), last_error = EXCLUDED.last_error, removed = EXCLUDED.removed,
				removed_total = kg_maintenance.removed_total + EXCLUDED.removed_total`,
			a.id.String(), res.Light, pgTime(now), failed, string(removed), res.Total())
		return dbErr(err, "keep what the retention did")
	})
}

// causeLimit is how many characters of the reason of a failed round are kept.
const causeLimit = 300

// causeText is the reason a round failed as it is kept: the code and what the store said, which holds the names of tables and numbers and no value of a record
// (the statements of a round name numbers alone).
func causeText(err error) string {
	text := string(kernel.CodeOf(err)) + ": " + err.Error()
	if r := []rune(text); len(r) > causeLimit {
		text = string(r[:causeLimit]) + "..."
	}
	return text
}
