package pgduplicates

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// Store is core.duplicates's Store on one database. The pool is the caller's: closing it is the caller's too.
type Store struct{ pool *pgconn.Pool }

var _ duplicates.Store = (*Store)(nil)

// NewStore makes the Store over a pool of the connection base.
func NewStore(pool *pgconn.Pool) *Store { return &Store{pool: pool} }

const candidateColumns = `candidate_id, type_id, obj_a, obj_b, verdict, score, evidence, sources, first_seq, last_seq, state, decision, stale_at`

type evidenceJSON struct {
	Name      string `json:"name"`
	ValueHash string `json:"value_hash"`
}

func scanCandidate(sc interface{ Scan(...any) error }) (duplicates.Candidate, error) {
	var (
		c            duplicates.Candidate
		a, b         string
		evidence, sr []byte
		staleAt      sql.NullTime
	)
	if err := sc.Scan(&c.ID, &c.Type, &a, &b, &c.Verdict, &c.Score, &evidence, &sr, &c.FirstSeq, &c.LastSeq, &c.State, &c.Decision, &staleAt); err != nil {
		return c, err
	}
	var err error
	if c.A, err = kernel.ParseID[graph.ObjectKind](a); err != nil {
		return c, err
	}
	if c.B, err = kernel.ParseID[graph.ObjectKind](b); err != nil {
		return c, err
	}
	var ev []evidenceJSON
	if err := json.Unmarshal(evidence, &ev); err != nil {
		return c, err
	}
	for _, e := range ev {
		c.Evidence = append(c.Evidence, duplicates.Evidence{Name: e.Name, ValueHash: e.ValueHash})
	}
	if err := json.Unmarshal(sr, &c.Sources); err != nil {
		return c, err
	}
	if len(c.Sources) == 0 {
		c.Sources = nil
	}
	if staleAt.Valid {
		c.StaleAt = staleAt.Time.UTC()
	}
	return c, nil
}

func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "null"
	}
	return string(b)
}

// Upsert implements duplicates.Store: a candidate that a person decided stays decided with its decision, and keeps the change number it was first seen at.
func (s *Store) Upsert(ctx context.Context, kg graph.KGID, c duplicates.Candidate) error {
	ev := make([]evidenceJSON, 0, len(c.Evidence))
	for _, e := range c.Evidence {
		ev = append(ev, evidenceJSON{Name: e.Name, ValueHash: e.ValueHash})
	}
	sources := c.Sources
	if sources == nil {
		sources = []string{}
	}
	var staleAt any
	if !c.StaleAt.IsZero() {
		staleAt = c.StaleAt.UTC()
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO dup_candidate (kg_id, `+candidateColumns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10, $11, $12, $13, $14)
			ON CONFLICT (kg_id, candidate_id) DO UPDATE SET verdict = EXCLUDED.verdict, score = EXCLUDED.score, evidence = EXCLUDED.evidence,
				sources = EXCLUDED.sources, last_seq = EXCLUDED.last_seq,
				state = CASE WHEN dup_candidate.state = 'decided' THEN 'decided' ELSE EXCLUDED.state END,
				decision = CASE WHEN dup_candidate.state = 'decided' THEN dup_candidate.decision ELSE EXCLUDED.decision END,
				stale_at = CASE WHEN dup_candidate.state <> 'decided' AND EXCLUDED.state = 'stale' THEN EXCLUDED.stale_at ELSE NULL END`,
			kg.String(), c.ID, c.Type, c.A.String(), c.B.String(), c.Verdict, c.Score, jsonText(ev), jsonText(sources), c.FirstSeq, c.LastSeq, c.State, c.Decision, staleAt)
		return e
	})
	return pgconn.DBErr(err, "keep a candidate of the duplicates")
}

// Get implements duplicates.Store.
func (s *Store) Get(ctx context.Context, kg graph.KGID, id string) (duplicates.Candidate, bool, error) {
	var c duplicates.Candidate
	found := false
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var e error
		c, e = scanCandidate(tx.QueryRowContext(ctx, `SELECT `+candidateColumns+` FROM dup_candidate WHERE kg_id = $1 AND candidate_id = $2`, kg.String(), id))
		if e == sql.ErrNoRows {
			return nil
		}
		found = e == nil
		return e
	})
	return c, found, pgconn.DBErr(err, "read a candidate of the duplicates")
}

// where makes the condition of a filter; args begin with the KG.
func where(kg graph.KGID, f duplicates.Filter) (string, []any) {
	args := []any{kg.String()}
	conds := []string{"kg_id = $1"}
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if f.Type != "" {
		add("type_id = ?", f.Type)
	}
	if f.Verdict != "" {
		add("verdict = ?", f.Verdict)
	}
	if f.MinScore > 0 {
		add("score >= ?", f.MinScore)
	}
	if f.State != "" {
		add("state = ?", f.State)
	}
	if !f.Object.IsZero() {
		args = append(args, f.Object.String())
		n := "$" + strconv.Itoa(len(args))
		conds = append(conds, "(obj_a = "+n+" OR obj_b = "+n+")")
	}
	if f.Source != "" {
		add("sources @> to_jsonb(?::text)", f.Source)
	}
	if f.Evidence != "" {
		add("evidence @> jsonb_build_array(jsonb_build_object('name', ?::text))", f.Evidence)
	}
	return strings.Join(conds, " AND "), args
}

// List implements duplicates.Store: the order is the score, falling, and then the id.
func (s *Store) List(ctx context.Context, kg graph.KGID, f duplicates.Filter, after string, limit int) ([]duplicates.Candidate, error) {
	cond, args := where(kg, f)
	if after != "" && f.AfterScore != nil {
		args = append(args, *f.AfterScore, after)
		n := strconv.Itoa(len(args))
		cond += ` AND (score < $` + strconv.Itoa(len(args)-1) + ` OR (score = $` + strconv.Itoa(len(args)-1) + ` AND candidate_id > $` + n + `))`
	} else if after != "" {
		args = append(args, after)
		n := strconv.Itoa(len(args))
		cond += ` AND (score < (SELECT score FROM dup_candidate WHERE kg_id = $1 AND candidate_id = $` + n + `)
			OR (score = (SELECT score FROM dup_candidate WHERE kg_id = $1 AND candidate_id = $` + n + `) AND candidate_id > $` + n + `))`
	}
	q := `SELECT ` + candidateColumns + ` FROM dup_candidate WHERE ` + cond + ` ORDER BY score DESC, candidate_id`
	if limit > 0 {
		args = append(args, limit)
		q += ` LIMIT $` + strconv.Itoa(len(args))
	}
	var out []duplicates.Candidate
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, q, args...)
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			c, e := scanCandidate(rows)
			if e != nil {
				return e
			}
			out = append(out, c)
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "list the candidates of the duplicates")
}

// Count implements duplicates.Store.
func (s *Store) Count(ctx context.Context, kg graph.KGID, f duplicates.Filter, limit int) (int, error) {
	cond, args := where(kg, f)
	q := `SELECT count(*) FROM (SELECT 1 FROM dup_candidate WHERE ` + cond
	if limit > 0 {
		args = append(args, limit)
		q += ` LIMIT $` + strconv.Itoa(len(args))
	}
	var n int
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error { return tx.QueryRowContext(ctx, q+`) c`, args...).Scan(&n) })
	return n, pgconn.DBErr(err, "count the candidates of the duplicates")
}

// Decide implements duplicates.Store.
func (s *Store) Decide(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, decision string) error {
	a, b = duplicates.Pair(a, b)
	id := duplicates.CandidateID(typeID, a, b)
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		// how far the apply of the decision before was says nothing of this one: it goes with the change of the decision, so no read sees the new decision as applied
		if _, e := tx.ExecContext(ctx, `DELETE FROM dup_apply a WHERE a.kg_id = $1 AND a.obj_a = $2 AND a.obj_b = $3
			AND EXISTS (SELECT 1 FROM dup_candidate c WHERE c.kg_id = a.kg_id AND c.candidate_id = $4 AND c.decision <> $5)`, kg.String(), a.String(), b.String(), id, decision); e != nil {
			return e
		}
		if decision == "" {
			if _, e := tx.ExecContext(ctx, `DELETE FROM dup_candidate WHERE kg_id = $1 AND candidate_id = $2 AND verdict = 'none'`, kg.String(), id); e != nil {
				return e
			}
			_, e := tx.ExecContext(ctx, `UPDATE dup_candidate SET state = 'open', decision = '', stale_at = NULL WHERE kg_id = $1 AND candidate_id = $2`, kg.String(), id)
			return e
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO dup_candidate (kg_id, `+candidateColumns+`) VALUES ($1, $2, $3, $4, $5, 'none', 0, '[]', '[]', 0, 0, 'decided', $6, NULL)
			ON CONFLICT (kg_id, candidate_id) DO UPDATE SET state = 'decided', decision = EXCLUDED.decision, stale_at = NULL`,
			kg.String(), id, typeID, a.String(), b.String(), decision)
		return e
	})
	return pgconn.DBErr(err, "keep what a person decided of a pair")
}

// Decision implements duplicates.Store.
func (s *Store) Decision(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID) (string, error) {
	var d string
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT decision FROM dup_candidate WHERE kg_id = $1 AND candidate_id = $2`, kg.String(), duplicates.CandidateID(typeID, a, b)).Scan(&d)
		if e == sql.ErrNoRows {
			return nil
		}
		return e
	})
	return d, pgconn.DBErr(err, "read what a person decided of a pair")
}

// StaleExcept implements duplicates.Store.
func (s *Store) StaleExcept(ctx context.Context, kg graph.KGID, obj graph.ObjectID, keep []string, at time.Time) error {
	if keep == nil {
		keep = []string{}
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `UPDATE dup_candidate SET state = 'stale', stale_at = $3 WHERE kg_id = $1 AND state = 'open' AND (obj_a = $2 OR obj_b = $2)
			AND candidate_id <> ALL (SELECT jsonb_array_elements_text($4::jsonb))`, kg.String(), obj.String(), at.UTC(), jsonText(keep))
		return e
	})
	return pgconn.DBErr(err, "make the candidates of an object stale")
}

// OpenOf implements duplicates.OpenBook.
func (s *Store) OpenOf(ctx context.Context, kg graph.KGID, ids []graph.ObjectID) (map[graph.ObjectID]bool, error) {
	refs := make([]string, len(ids))
	for i, id := range ids {
		refs[i] = id.String()
	}
	out := map[graph.ObjectID]bool{}
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, e := tx.QueryContext(ctx, `WITH asked AS (SELECT jsonb_array_elements_text($2::jsonb) AS ref)
			SELECT obj_a FROM dup_candidate WHERE kg_id = $1 AND state = 'open' AND obj_a IN (SELECT ref FROM asked)
			UNION SELECT obj_b FROM dup_candidate WHERE kg_id = $1 AND state = 'open' AND obj_b IN (SELECT ref FROM asked)`, kg.String(), jsonText(refs))
		if e != nil {
			return e
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var ref string
			if e := rows.Scan(&ref); e != nil {
				return e
			}
			id, e := kernel.ParseID[graph.ObjectKind](ref)
			if e != nil {
				return e
			}
			out[id] = true
		}
		return rows.Err()
	})
	return out, pgconn.DBErr(err, "find the objects that are in an open candidate")
}

// Purge implements duplicates.Store.
func (s *Store) Purge(ctx context.Context, kg graph.KGID, before time.Time) (int, error) {
	var n int64
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		res, e := tx.ExecContext(ctx, `DELETE FROM dup_candidate WHERE kg_id = $1 AND state = 'stale' AND stale_at < $2`, kg.String(), before.UTC())
		if e != nil {
			return e
		}
		n, e = res.RowsAffected()
		return e
	})
	return int(n), pgconn.DBErr(err, "let go of the stale candidates")
}

type passJSON struct {
	At         time.Time `json:"at"`
	Seen       int       `json:"seen"`
	Candidates int       `json:"candidates"`
	Shared     int       `json:"shared"`
	Conflicts  int       `json:"conflicts"`
	Millis     int64     `json:"millis"`
}

// State implements duplicates.Store: a KG that has not been scanned has the state of nothing seen.
func (s *Store) State(ctx context.Context, kg graph.KGID) (duplicates.ScanState, error) {
	var st duplicates.ScanState
	err := s.pool.Tx(ctx, pgconn.RoleAPIRead, true, func(tx *sql.Tx) error {
		var last, capped, rescans []byte
		e := tx.QueryRowContext(ctx, `SELECT watermark_seq, passes, shared_value, conflicts, last_pass, cap_reached, rescans FROM dup_scan_state WHERE kg_id = $1`,
			kg.String()).Scan(&st.Watermark, &st.Passes, &st.Shared, &st.Conflicts, &last, &capped, &rescans)
		if e == sql.ErrNoRows {
			return nil
		}
		if e != nil {
			return e
		}
		var p passJSON
		if e := json.Unmarshal(last, &p); e != nil {
			return e
		}
		st.Last = duplicates.PassSummary{At: p.At.UTC(), Seen: p.Seen, Candidates: p.Candidates, Shared: p.Shared, Conflicts: p.Conflicts, Millis: p.Millis}
		if e := json.Unmarshal(capped, &st.CapReached); e != nil {
			return e
		}
		if e := json.Unmarshal(rescans, &st.Rescans); e != nil {
			return e
		}
		if len(st.Rescans) == 0 {
			st.Rescans = nil
		}
		return nil
	})
	return st, pgconn.DBErr(err, "read the state of the scan of the duplicates")
}

// SetState implements duplicates.Store; the rescans are left as they are.
func (s *Store) SetState(ctx context.Context, kg graph.KGID, st duplicates.ScanState) error {
	last := passJSON{At: st.Last.At.UTC(), Seen: st.Last.Seen, Candidates: st.Last.Candidates, Shared: st.Last.Shared, Conflicts: st.Last.Conflicts, Millis: st.Last.Millis}
	capped := st.CapReached
	if capped == nil {
		capped = []string{}
	}
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, `INSERT INTO dup_scan_state (kg_id, watermark_seq, passes, shared_value, conflicts, last_pass, cap_reached) VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb)
			ON CONFLICT (kg_id) DO UPDATE SET watermark_seq = EXCLUDED.watermark_seq, passes = EXCLUDED.passes, shared_value = EXCLUDED.shared_value,
				conflicts = EXCLUDED.conflicts, last_pass = EXCLUDED.last_pass, cap_reached = EXCLUDED.cap_reached`,
			kg.String(), st.Watermark, st.Passes, st.Shared, st.Conflicts, jsonText(last), jsonText(capped))
		return e
	})
	return pgconn.DBErr(err, "keep the state of the scan of the duplicates")
}

// AskRescan implements duplicates.Store.
func (s *Store) AskRescan(ctx context.Context, kg graph.KGID, typeID string) error {
	return s.setRescan(ctx, kg, typeID, "", false)
}

// SetRescan implements duplicates.Store.
func (s *Store) SetRescan(ctx context.Context, kg graph.KGID, typeID, after string, done bool) error {
	return s.setRescan(ctx, kg, typeID, after, done)
}

func (s *Store) setRescan(ctx context.Context, kg graph.KGID, typeID, after string, done bool) error {
	err := s.pool.Tx(ctx, pgconn.RoleApplier, false, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, `INSERT INTO dup_scan_state (kg_id) VALUES ($1) ON CONFLICT (kg_id) DO NOTHING`, kg.String()); e != nil {
			return e
		}
		if done {
			_, e := tx.ExecContext(ctx, `UPDATE dup_scan_state SET rescans = rescans - $2 WHERE kg_id = $1`, kg.String(), typeID)
			return e
		}
		_, e := tx.ExecContext(ctx, `UPDATE dup_scan_state SET rescans = jsonb_set(rescans, ARRAY[$2::text], to_jsonb($3::text), true) WHERE kg_id = $1`, kg.String(), typeID, after)
		return e
	})
	return pgconn.DBErr(err, "keep the type to be scanned again")
}
