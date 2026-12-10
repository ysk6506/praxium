package pgalert

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Store is core.alert's Store on one database. The pool is the caller's: closing it is the caller's too.
type Store struct{ pool *pgconn.Pool }

var _ alert.Store = (*Store)(nil)

// New makes the Store over a pool of the connection base.
func New(pool *pgconn.Pool) *Store { return &Store{pool: pool} }

func micro(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return micro(*t)
}

func utc(n sql.NullTime) *time.Time {
	if !n.Valid {
		return nil
	}
	t := n.Time.UTC()
	return &t
}

// do runs fn in one transaction on the server that takes the writes.
func (s *Store) do(ctx context.Context, what string, fn func(tx *sql.Tx) error) error {
	if err := s.pool.Tx(ctx, pgconn.RoleApplier, false, fn); err != nil {
		return pgconn.DBErr(err, what)
	}
	return nil
}

// Cursor implements alert.Store.
func (s *Store) Cursor(ctx context.Context) (seq int64, have bool, err error) {
	err = s.do(ctx, "read the cursor of the alerts", func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT seq FROM alert_cursor WHERE only_row = 1`).Scan(&seq)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		have = e == nil
		return e
	})
	return seq, have, err
}

const issueColumns = `i.issue_id, i.kg_id, i.root_kind, i.root_id, i.state, i.first_opened, o.recurrence, o.opened_at, o.resolved_at, o.severity, o.rule_id, o.route,
	o.check_name, o.acked_by, o.acked_at`

const issueFrom = ` FROM alert_issue i JOIN alert_occurrence o ON o.issue_id = i.issue_id AND o.recurrence = i.recurrence`

func scanIssue(rows interface{ Scan(...any) error }) (alert.Issue, error) {
	var is alert.Issue
	var resolved, acked sql.NullTime
	err := rows.Scan(&is.ID, &is.KG, &is.RootKind, &is.RootID, &is.State, &is.FirstOpened, &is.Recurrence, &is.OpenedAt, &resolved, &is.Severity, &is.RuleID, &is.Route,
		&is.Check, &is.AckedBy, &acked)
	is.IssueID = is.ID
	is.FirstOpened, is.OpenedAt = is.FirstOpened.UTC(), is.OpenedAt.UTC()
	is.ResolvedAt, is.AckedAt = utc(resolved), utc(acked)
	return is, err
}

// Issue implements alert.Store.
func (s *Store) Issue(ctx context.Context, id string) (is alert.Issue, found bool, err error) {
	err = s.do(ctx, "read an issue", func(tx *sql.Tx) error {
		var e error
		is, e = scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+issueFrom+` WHERE i.issue_id = $1`, id))
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		found = e == nil
		return e
	})
	return is, found, err
}

// Issues implements alert.Store.
func (s *Store) Issues(ctx context.Context, q alert.IssueQuery) (out []alert.Issue, err error) {
	err = s.do(ctx, "read the issues", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT `+issueColumns+issueFrom+` WHERE ($1 = '' OR i.kg_id = $1) AND ($2 = '' OR i.state = $2) ORDER BY i.issue_id`, q.KG, q.State)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			is, e := scanIssue(rows)
			if e != nil {
				return e
			}
			out = append(out, is)
		}
		return rows.Err()
	})
	return out, err
}

// Occurrences implements alert.Store.
func (s *Store) Occurrences(ctx context.Context, id string) (out []alert.Occurrence, err error) {
	err = s.do(ctx, "read the occurrences of an issue", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT issue_id, recurrence, opened_at, resolved_at, severity, rule_id, route, check_name, acked_by, acked_at
			FROM alert_occurrence WHERE issue_id = $1 ORDER BY recurrence`, id)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var o alert.Occurrence
			var resolved, acked sql.NullTime
			if e := rows.Scan(&o.IssueID, &o.Recurrence, &o.OpenedAt, &resolved, &o.Severity, &o.RuleID, &o.Route, &o.Check, &o.AckedBy, &acked); e != nil {
				return e
			}
			o.OpenedAt, o.ResolvedAt, o.AckedAt = o.OpenedAt.UTC(), utc(resolved), utc(acked)
			out = append(out, o)
		}
		return rows.Err()
	})
	return out, err
}

// Members implements alert.Store.
func (s *Store) Members(ctx context.Context, id string) (out []alert.Member, err error) {
	err = s.do(ctx, "read what is under an issue", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT issue_id, resource_kind, resource_id, health_state FROM alert_member WHERE issue_id = $1 ORDER BY resource_kind, resource_id`, id)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var m alert.Member
			if e := rows.Scan(&m.IssueID, &m.Kind, &m.ID, &m.State); e != nil {
				return e
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	return out, err
}

// IssuesOfMember implements alert.Store.
func (s *Store) IssuesOfMember(ctx context.Context, kg, kind, id string) (out []string, err error) {
	err = s.do(ctx, "read the issues of a resource", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT m.issue_id FROM alert_member m JOIN alert_issue i ON i.issue_id = m.issue_id
			WHERE m.resource_kind = $1 AND m.resource_id = $2 AND i.kg_id = $3 AND i.state = 'open' ORDER BY m.issue_id`, kind, id, kg)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var x string
			if e := rows.Scan(&x); e != nil {
				return e
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// Apply implements alert.Store: everything of the change in one transaction.
func (s *Store) Apply(ctx context.Context, ch alert.Change) error {
	return s.do(ctx, "keep what a transition made", func(tx *sql.Tx) error {
		for _, step := range []func(context.Context, *sql.Tx, alert.Change) error{applyOpened, applyMembers, applyEnds, applyDeliveries, applyCursor} {
			if err := step(ctx, tx, ch); err != nil {
				return err
			}
		}
		return nil
	})
}

// run does the statements in order and stops at the first that fails.
func run(ctx context.Context, tx *sql.Tx, stmts ...stmt) error {
	for _, st := range stmts {
		if _, err := tx.ExecContext(ctx, st.sql, st.args...); err != nil {
			return err
		}
	}
	return nil
}

type stmt struct {
	sql  string
	args []any
}

func applyOpened(ctx context.Context, tx *sql.Tx, ch alert.Change) error {
	for _, o := range ch.Opened {
		err := run(ctx, tx,
			stmt{`INSERT INTO alert_issue (issue_id, kg_id, root_kind, root_id, state, recurrence, first_opened) VALUES ($1, $2, $3, $4, 'open', $5, $6)
				ON CONFLICT (issue_id) DO UPDATE SET state = 'open', recurrence = EXCLUDED.recurrence`, []any{o.IssueID, o.KG, o.RootKind, o.RootID, o.Recurrence, micro(o.OpenedAt)}},
			stmt{`INSERT INTO alert_occurrence (issue_id, recurrence, opened_at, severity, rule_id, route, check_name) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
				[]any{o.IssueID, o.Recurrence, micro(o.OpenedAt), o.Severity, o.RuleID, o.Route, o.Check}})
		if err != nil {
			return err
		}
	}
	return nil
}

func applyMembers(ctx context.Context, tx *sql.Tx, ch alert.Change) error {
	for _, m := range ch.Add {
		if err := run(ctx, tx, stmt{`INSERT INTO alert_member (issue_id, resource_kind, resource_id, health_state) VALUES ($1, $2, $3, $4)
				ON CONFLICT (issue_id, resource_kind, resource_id) DO UPDATE SET health_state = EXCLUDED.health_state`, []any{m.IssueID, m.Kind, m.ID, m.State}}); err != nil {
			return err
		}
	}
	for _, m := range ch.Drop {
		if err := run(ctx, tx, stmt{`DELETE FROM alert_member WHERE issue_id = $1 AND resource_kind = $2 AND resource_id = $3`, []any{m.IssueID, m.Kind, m.ID}}); err != nil {
			return err
		}
	}
	return nil
}

func applyEnds(ctx context.Context, tx *sql.Tx, ch alert.Change) error {
	for _, c := range ch.Checks {
		if err := run(ctx, tx, stmt{`UPDATE alert_occurrence SET check_name = $3 WHERE issue_id = $1 AND recurrence = $2`, []any{c.IssueID, c.Recurrence, c.Check}}); err != nil {
			return err
		}
	}
	for _, r := range ch.Resolved {
		err := run(ctx, tx,
			stmt{`UPDATE alert_occurrence SET resolved_at = $3 WHERE issue_id = $1 AND recurrence = $2`, []any{r.IssueID, r.Recurrence, micro(r.At)}},
			stmt{`UPDATE alert_issue SET state = 'resolved' WHERE issue_id = $1`, []any{r.IssueID}},
			stmt{`DELETE FROM alert_member WHERE issue_id = $1`, []any{r.IssueID}})
		if err != nil {
			return err
		}
	}
	return nil
}

func applyDeliveries(ctx context.Context, tx *sql.Tx, ch alert.Change) error {
	for _, d := range ch.Deliveries {
		if err := run(ctx, tx, stmt{`INSERT INTO alert_delivery (dedupe_key, kg_id, issue_id, recurrence, event, route, state, next_attempt, created_at, body)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (dedupe_key) DO NOTHING`,
			[]any{d.Key, d.KG, d.IssueID, d.Recurrence, d.Event, d.Route, d.State, micro(d.NextAt), micro(d.CreatedAt), d.Body}}); err != nil {
			return err
		}
	}
	return nil
}

func applyCursor(ctx context.Context, tx *sql.Tx, ch alert.Change) error {
	if !ch.SetCursor {
		return nil
	}
	return run(ctx, tx, stmt{`INSERT INTO alert_cursor (only_row, seq) VALUES (1, $1) ON CONFLICT (only_row) DO UPDATE SET seq = EXCLUDED.seq`, []any{ch.Cursor}})
}

// Acknowledge implements alert.Store.
func (s *Store) Acknowledge(ctx context.Context, id, by string, at time.Time) (occ alert.Occurrence, changed bool, err error) {
	err = s.do(ctx, "acknowledge an issue", func(tx *sql.Tx) error {
		var state string
		if e := tx.QueryRowContext(ctx, `SELECT state FROM alert_issue WHERE issue_id = $1 FOR UPDATE`, id).Scan(&state); e != nil {
			if errors.Is(e, sql.ErrNoRows) {
				return alert.ErrNotOpen
			}
			return e
		}
		if state != alert.StateOpen {
			return alert.ErrNotOpen
		}
		res, e := tx.ExecContext(ctx, `UPDATE alert_occurrence o SET acked_by = $2, acked_at = $3 FROM alert_issue i
			WHERE o.issue_id = i.issue_id AND o.recurrence = i.recurrence AND i.issue_id = $1 AND o.acked_at IS NULL`, id, by, micro(at))
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		changed = n > 0
		is, e := scanIssue(tx.QueryRowContext(ctx, `SELECT `+issueColumns+issueFrom+` WHERE i.issue_id = $1`, id))
		occ = is.Occurrence
		return e
	})
	if errors.Is(err, alert.ErrNotOpen) {
		return occ, false, alert.ErrNotOpen
	}
	return occ, changed, err
}

// Silence implements alert.Store.
func (s *Store) Silence(ctx context.Context, sl alert.Silence) (out alert.Silence, err error) {
	err = s.do(ctx, "silence an issue", func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `UPDATE alert_silence SET ended_at = $2, ended_by = $3 WHERE issue_id = $1 AND ended_at IS NULL AND from_at <= $2 AND until_at > $2`,
			sl.IssueID, micro(sl.From), sl.By); e != nil {
			return e
		}
		out = sl
		out.From, out.Until = micro(sl.From), micro(sl.Until)
		return tx.QueryRowContext(ctx, `INSERT INTO alert_silence (issue_id, from_at, until_at, reason, by_who) VALUES ($1, $2, $3, $4, $5) RETURNING silence_id`,
			sl.IssueID, out.From, out.Until, sl.Reason, sl.By).Scan(&out.ID)
	})
	return out, err
}

// EndSilence implements alert.Store.
func (s *Store) EndSilence(ctx context.Context, id, by string, at time.Time) (ended bool, err error) {
	err = s.do(ctx, "end the silence of an issue", func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `UPDATE alert_silence SET ended_at = $2, ended_by = $3 WHERE issue_id = $1 AND ended_at IS NULL AND from_at <= $2 AND until_at > $2`, id, micro(at), by)
		if e != nil {
			return e
		}
		n, _ := res.RowsAffected()
		ended = n > 0
		return nil
	})
	return ended, err
}

const silenceColumns = `silence_id, issue_id, from_at, until_at, reason, by_who, ended_at, ended_by`

func scanSilence(rows interface{ Scan(...any) error }) (alert.Silence, error) {
	var sl alert.Silence
	var ended sql.NullTime
	err := rows.Scan(&sl.ID, &sl.IssueID, &sl.From, &sl.Until, &sl.Reason, &sl.By, &ended, &sl.EndedBy)
	sl.From, sl.Until, sl.EndedAt = sl.From.UTC(), sl.Until.UTC(), utc(ended)
	return sl, err
}

// ActiveSilence implements alert.Store.
func (s *Store) ActiveSilence(ctx context.Context, id string, at time.Time) (sl alert.Silence, found bool, err error) {
	err = s.do(ctx, "read the silence of an issue", func(tx *sql.Tx) error {
		var e error
		sl, e = scanSilence(tx.QueryRowContext(ctx, `SELECT `+silenceColumns+` FROM alert_silence WHERE issue_id = $1 AND ended_at IS NULL AND from_at <= $2 AND until_at > $2
			ORDER BY silence_id DESC LIMIT 1`, id, micro(at)))
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		found = e == nil
		return e
	})
	return sl, found, err
}

// Silences implements alert.Store.
func (s *Store) Silences(ctx context.Context, id string) (out []alert.Silence, err error) {
	err = s.do(ctx, "read the silences of an issue", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT `+silenceColumns+` FROM alert_silence WHERE issue_id = $1 ORDER BY silence_id`, id)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			sl, e := scanSilence(rows)
			if e != nil {
				return e
			}
			out = append(out, sl)
		}
		return rows.Err()
	})
	return out, err
}

const deliveryColumns = `delivery_id, dedupe_key, kg_id, issue_id, recurrence, event, route, state, attempts, next_attempt, last_attempt, last_error, sent_at, created_at, body`

func scanDelivery(rows interface{ Scan(...any) error }) (alert.Delivery, error) {
	var d alert.Delivery
	var last, sent sql.NullTime
	err := rows.Scan(&d.ID, &d.Key, &d.KG, &d.IssueID, &d.Recurrence, &d.Event, &d.Route, &d.State, &d.Attempts, &d.NextAt, &last, &d.LastError, &sent, &d.CreatedAt, &d.Body)
	d.NextAt, d.CreatedAt, d.LastAt, d.SentAt = d.NextAt.UTC(), d.CreatedAt.UTC(), utc(last), utc(sent)
	return d, err
}

func (s *Store) deliveries(ctx context.Context, what, where string, args ...any) (out []alert.Delivery, err error) {
	err = s.do(ctx, what, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT `+deliveryColumns+` FROM alert_delivery `+where, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			d, e := scanDelivery(rows)
			if e != nil {
				return e
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// DueDeliveries implements alert.Store.
func (s *Store) DueDeliveries(ctx context.Context, now time.Time, limit int) ([]alert.Delivery, error) {
	return s.deliveries(ctx, "read what is due to be handed over", `WHERE state IN ('pending', 'failed') AND next_attempt <= $1 ORDER BY delivery_id LIMIT $2`, micro(now), limit)
}

// Deliveries implements alert.Store.
func (s *Store) Deliveries(ctx context.Context, issue string) ([]alert.Delivery, error) {
	return s.deliveries(ctx, "read what was handed over", `WHERE ($1 = '' OR issue_id = $1) ORDER BY delivery_id`, issue)
}

// FinishDelivery implements alert.Store.
func (s *Store) FinishDelivery(ctx context.Context, id int64, res alert.Result) error {
	return s.do(ctx, "keep how a hand-over came out", func(tx *sql.Tx) error {
		var sent any
		if res.State == alert.DeliverySent {
			sent = micro(res.At)
		}
		_, e := tx.ExecContext(ctx, `UPDATE alert_delivery SET state = $2, attempts = $3, last_attempt = $4, next_attempt = $5, last_error = $6, sent_at = COALESCE($7, sent_at) WHERE delivery_id = $1`,
			id, res.State, res.Attempts, micro(res.At), micro(res.NextAt), res.Error, sent)
		return e
	})
}

// RecordBeat implements alert.Store.
func (s *Store) RecordBeat(ctx context.Context, route string, at time.Time, ok bool, errCode string) error {
	return s.do(ctx, "keep a heartbeat", func(tx *sql.Tx) error {
		if ok {
			_, e := tx.ExecContext(ctx, `INSERT INTO alert_beat (route, last_beat, last_ok, last_error, failures) VALUES ($1, $2, $2, '', 0)
				ON CONFLICT (route) DO UPDATE SET last_beat = EXCLUDED.last_beat, last_ok = EXCLUDED.last_ok, last_error = '', failures = 0`, route, micro(at))
			return e
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO alert_beat (route, last_beat, last_error, failures) VALUES ($1, $2, $3, 1)
			ON CONFLICT (route) DO UPDATE SET last_beat = EXCLUDED.last_beat, last_error = EXCLUDED.last_error, failures = alert_beat.failures + 1`, route, micro(at), errCode)
		return e
	})
}

// Beats implements alert.Store.
func (s *Store) Beats(ctx context.Context) (out []alert.Beat, err error) {
	err = s.do(ctx, "read the heartbeats", func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT route, last_beat, last_ok, last_error, failures FROM alert_beat ORDER BY route`)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var b alert.Beat
			var ok sql.NullTime
			if e := rows.Scan(&b.Route, &b.LastAt, &ok, &b.LastError, &b.Failures); e != nil {
				return e
			}
			b.LastAt, b.LastOKAt = b.LastAt.UTC(), utc(ok)
			out = append(out, b)
		}
		return rows.Err()
	})
	return out, err
}
