package pgobserve

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/observe"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Store is core.observe's Store on one database. The pool is the caller's: closing it is the caller's too.
type Store struct{ pool *pgconn.Pool }

var _ observe.Store = (*Store)(nil)

// New makes the Store over a pool of the connection base.
func New(pool *pgconn.Pool) *Store { return &Store{pool: pool} }

// batch is how many signals one statement writes (14 columns each).
const batch = 400

func micro(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// AppendSignals implements observe.Store: a signal with the key of one that is there replaces it.
func (s *Store) AppendSignals(ctx context.Context, signals []observe.Signal) error {
	for _, sg := range signals {
		if err := sg.Validate(); err != nil {
			return err
		}
	}
	for len(signals) > 0 {
		n := min(batch, len(signals))
		chunk := signals[:n]
		signals = signals[n:]
		var sb strings.Builder
		sb.WriteString(`INSERT INTO metric_point (kg_id, resource_kind, resource_id, detail_key, metric, window_kind, window_start, run_no, value, numerator, denominator, definition_set, kg_version, change_seq) VALUES `)
		args := make([]any, 0, len(chunk)*14)
		for i, sg := range chunk {
			if i > 0 {
				sb.WriteString(",")
			}
			b := i * 14
			sb.WriteString("(")
			for j := 1; j <= 14; j++ {
				if j > 1 {
					sb.WriteString(",")
				}
				fmt.Fprintf(&sb, "$%d", b+j)
			}
			sb.WriteString(")")
			args = append(args, sg.KG, sg.Kind, sg.ID, sg.Detail, sg.Metric, sg.Window, micro(sg.At), sg.Run, sg.Value, sg.Num, sg.Den, sg.Set, sg.Version, sg.Seq)
		}
		sb.WriteString(` ON CONFLICT (kg_id, resource_kind, resource_id, detail_key, metric, window_kind, window_start, run_no) DO UPDATE SET
			value = EXCLUDED.value, numerator = EXCLUDED.numerator, denominator = EXCLUDED.denominator, definition_set = EXCLUDED.definition_set,
			kg_version = EXCLUDED.kg_version, change_seq = EXCLUDED.change_seq`)
		err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, sb.String(), args...)
			return e
		})
		if err != nil {
			return pgconn.DBErr(err, "write the signals of the observability")
		}
	}
	return nil
}

const pointColumns = `kg_id, resource_kind, resource_id, detail_key, metric, window_kind, window_start, run_no, value, numerator, denominator, definition_set, kg_version, change_seq`

func scanPoints(rows *sql.Rows) ([]observe.Signal, error) {
	defer rows.Close()
	var out []observe.Signal
	for rows.Next() {
		var s observe.Signal
		if err := rows.Scan(&s.KG, &s.Kind, &s.ID, &s.Detail, &s.Metric, &s.Window, &s.At, &s.Run, &s.Value, &s.Num, &s.Den, &s.Set, &s.Version, &s.Seq); err != nil {
			return nil, err
		}
		s.At = s.At.UTC()
		out = append(out, s)
	}
	return out, rows.Err()
}

// signalWhere makes the condition of a query of signals and the values it binds.
func signalWhere(q observe.SignalQuery) (string, []any) {
	var conds []string
	var args []any
	add := func(col string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf("%s $%d", col, len(args)))
	}
	for _, f := range []struct{ col, val string }{
		{"kg_id =", q.KG}, {"resource_kind =", q.Kind}, {"resource_id =", q.ID}, {"detail_key =", q.Detail}, {"window_kind =", q.Window},
	} {
		if f.val != "" {
			add(f.col, f.val)
		}
	}
	if q.Run != 0 {
		add("run_no =", q.Run)
	}
	if q.Seq != 0 {
		add("change_seq =", q.Seq)
	}
	if len(q.Metrics) > 0 {
		var ph []string
		for _, m := range q.Metrics {
			args = append(args, m)
			ph = append(ph, fmt.Sprintf("$%d", len(args)))
		}
		conds = append(conds, "metric IN ("+strings.Join(ph, ",")+")")
	}
	if !q.Since.IsZero() {
		add("window_start >=", micro(q.Since))
	}
	if !q.Until.IsZero() {
		add("window_start <=", micro(q.Until))
	}
	if len(conds) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// Signals implements observe.Store.
func (s *Store) Signals(ctx context.Context, q observe.SignalQuery) ([]observe.Signal, error) {
	where, args := signalWhere(q)
	dir := "ASC"
	if q.Newest {
		dir = "DESC"
	}
	limit := q.Limit
	if limit < 1 || limit > observe.MaxSignals {
		limit = observe.MaxSignals
	}
	stmt := fmt.Sprintf(`SELECT %s FROM metric_point%s ORDER BY window_start %s, run_no %s, resource_kind, resource_id, metric, detail_key LIMIT %d`, pointColumns, where, dir, dir, limit)
	var out []observe.Signal
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, stmt, args...)
		if e != nil {
			return e
		}
		out, e = scanPoints(rows)
		return e
	})
	if err != nil {
		return nil, pgconn.DBErr(err, "read the signals of the observability")
	}
	observe.SortSignals(out, q.Newest)
	return out, nil
}

// LatestSignals implements observe.Store.
func (s *Store) LatestSignals(ctx context.Context, kg, metric, kind, window string) ([]observe.Signal, error) {
	args := []any{kg, metric, kind}
	w := ""
	if window != "" {
		args = append(args, window)
		w = " AND window_kind = $4"
	}
	stmt := `SELECT DISTINCT ON (resource_id, detail_key) ` + pointColumns + ` FROM metric_point WHERE kg_id = $1 AND metric = $2 AND resource_kind = $3` + w +
		` ORDER BY resource_id, detail_key, window_start DESC, run_no DESC`
	var out []observe.Signal
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, stmt, args...)
		if e != nil {
			return e
		}
		out, e = scanPoints(rows)
		return e
	})
	if err != nil {
		return nil, pgconn.DBErr(err, "read the newest signals of the observability")
	}
	observe.SortSignals(out, false)
	return out, nil
}

func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// ReplaceHealth implements observe.Store: one transaction holds the lock of the KG, reads what is there, and writes the new rows and the transitions.
func (s *Store) ReplaceHealth(ctx context.Context, kg string, rows []observe.Health, at time.Time) ([]observe.Transition, error) {
	at = micro(at)
	var made []observe.Transition
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "observe-health:"+kg); e != nil {
			return e
		}
		prev, e := readHealth(ctx, tx, kg)
		if e != nil {
			return e
		}
		next, trs := observe.Reconcile(prev, rows, kg, at)
		if _, e = tx.ExecContext(ctx, `DELETE FROM health_state WHERE kg_id = $1`, kg); e != nil {
			return e
		}
		for _, r := range next {
			if _, e = tx.ExecContext(ctx, `INSERT INTO health_state (kg_id, resource_kind, resource_id, health_state, own_state, checks, cause_refs, since, evaluated_at, definition_set)
				VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb, $8, $9, $10)`, kg, r.Kind, r.ID, r.State, r.Own, marshal(r.Checks), marshal(r.Causes), micro(r.Since), at, r.Set); e != nil {
				return e
			}
		}
		made = made[:0]
		for _, t := range trs {
			if e = tx.QueryRowContext(ctx, `INSERT INTO health_transition (kg_id, resource_kind, resource_id, from_state, to_state, at, cause_refs)
				VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb) RETURNING seq`, kg, t.Kind, t.ID, t.From, t.To, at, marshal(t.Causes)).Scan(&t.Seq); e != nil {
				return e
			}
			made = append(made, t)
		}
		return nil
	})
	if err != nil {
		return nil, pgconn.DBErr(err, "write the health of the observability")
	}
	return made, nil
}

func readHealth(ctx context.Context, tx *sql.Tx, kg string) ([]observe.Health, error) {
	rows, err := tx.QueryContext(ctx, `SELECT resource_kind, resource_id, health_state, own_state, checks, cause_refs, since, evaluated_at, definition_set FROM health_state WHERE kg_id = $1`, kg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []observe.Health
	for rows.Next() {
		h := observe.Health{KG: kg}
		var checks, causes []byte
		if err := rows.Scan(&h.Kind, &h.ID, &h.State, &h.Own, &checks, &causes, &h.Since, &h.Evaluated, &h.Set); err != nil {
			return nil, err
		}
		h.Since, h.Evaluated = h.Since.UTC(), h.Evaluated.UTC()
		if err := json.Unmarshal(checks, &h.Checks); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(causes, &h.Causes); err != nil {
			return nil, err
		}
		if h.Checks == nil {
			h.Checks = []observe.Check{}
		}
		if h.Causes == nil {
			h.Causes = []observe.CauseRef{}
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// Health implements observe.Store.
func (s *Store) Health(ctx context.Context, kg string) ([]observe.Health, error) {
	var out []observe.Health
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var e error
		out, e = readHealth(ctx, tx, kg)
		return e
	})
	if err != nil {
		return nil, pgconn.DBErr(err, "read the health of the observability")
	}
	observe.SortHealth(out)
	return out, nil
}

// Transitions implements observe.Store.
func (s *Store) Transitions(ctx context.Context, kg string, after int64, limit int) ([]observe.Transition, error) {
	if limit < 1 {
		limit = 1000
	}
	var out []observe.Transition
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT seq, kg_id, resource_kind, resource_id, from_state, to_state, at, cause_refs FROM health_transition
			WHERE seq > $1 AND ($2 = '' OR kg_id = $2) ORDER BY seq LIMIT $3`, after, kg, limit)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var t observe.Transition
			var causes []byte
			if e := rows.Scan(&t.Seq, &t.KG, &t.Kind, &t.ID, &t.From, &t.To, &t.At, &causes); e != nil {
				return e
			}
			t.At = t.At.UTC()
			if e := json.Unmarshal(causes, &t.Causes); e != nil {
				return e
			}
			if t.Causes == nil {
				t.Causes = []observe.CauseRef{}
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, pgconn.DBErr(err, "read the transitions of the observability")
	}
	return out, nil
}

// AppendJudgements implements observe.Store.
func (s *Store) AppendJudgements(ctx context.Context, rows []observe.Judgement) error {
	if len(rows) == 0 {
		return nil
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		for _, j := range rows {
			if _, e := tx.ExecContext(ctx, `INSERT INTO objective_judgement (kg_id, objective_id, at, outcome, observed) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (kg_id, objective_id, at) DO UPDATE SET outcome = EXCLUDED.outcome, observed = EXCLUDED.observed`, j.KG, j.Objective, micro(j.At), j.Outcome, j.Observed); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return pgconn.DBErr(err, "write the judgements of the objectives")
	}
	return nil
}

// Judgements implements observe.Store.
func (s *Store) Judgements(ctx context.Context, kg, objective string, since time.Time) ([]observe.Judgement, error) {
	var out []observe.Judgement
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `SELECT kg_id, objective_id, at, outcome, observed FROM objective_judgement
			WHERE kg_id = $1 AND ($2 = '' OR objective_id = $2) AND at >= $3 ORDER BY at`, kg, objective, micro(since))
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var j observe.Judgement
			if e := rows.Scan(&j.KG, &j.Objective, &j.At, &j.Outcome, &j.Observed); e != nil {
				return e
			}
			j.At = j.At.UTC()
			out = append(out, j)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, pgconn.DBErr(err, "read the judgements of the objectives")
	}
	return out, nil
}
