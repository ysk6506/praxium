package pgstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// AuditLine is one line of the audit record as the table keeps it (ADR-0194 8). The composition root joins it to access.AuditEntry: this unit does
// not import the access unit, as it does not for the identity records.
type AuditLine struct {
	Seq        int64
	At         time.Time
	Actor      string
	ActorKind  string
	Action     string
	TargetKind string
	TargetID   string
	KG         string
	Outcome    string
	TraceID    string
	// Detail is JSON text of an object.
	Detail string
}

// AuditPick picks lines: a field that is set must be equal. The newest come first, at most Limit.
type AuditPick struct {
	Action, Actor, TargetKind, TargetID, Outcome string
	Since, Until                                 time.Time
	// BeforeSeq, when positive, picks only the lines below this number (the next page of a long window).
	BeforeSeq int64
	Limit     int
}

// AuditTable is the table of the audit record of the database this Store is open on. It shares the pool, so closing the Store closes it too.
type AuditTable struct{ rt router }

// Audit returns the audit record of the database.
func (s *Store) Audit() *AuditTable { return &AuditTable{rt: s.rt} }

func (a *AuditTable) shard() (*shard, error) { return a.rt.locate(graph.KGID{}) }

// Append adds a line. The time is the line's own (the moment the thing happened) and is never changed after.
func (a *AuditTable) Append(ctx context.Context, l AuditLine) error {
	sh, err := a.shard()
	if err != nil {
		return err
	}
	detail := l.Detail
	if detail == "" {
		detail = "{}"
	}
	if !json.Valid([]byte(detail)) {
		return kernel.Errorf(kernel.CodeInvalidValue, "the detail of an audit line is JSON")
	}
	err = sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		_, qerr := tx.ExecContext(ctx, `INSERT INTO audit_record (at, actor, actor_kind, action, target_kind, target_id, kg, outcome, trace_id, detail)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb)`,
			l.At.UTC(), l.Actor, l.ActorKind, l.Action, l.TargetKind, l.TargetID, l.KG, l.Outcome, l.TraceID, detail)
		return qerr
	})
	if err != nil {
		return dbErr(err, "append a line to the audit record")
	}
	return nil
}

// Query gives the lines a pick names, the newest first.
func (a *AuditTable) Query(ctx context.Context, p AuditPick) ([]AuditLine, error) {
	sh, err := a.shard()
	if err != nil {
		return nil, err
	}
	q, args := auditSelect(p)
	var out []AuditLine
	err = sh.tx(ctx, RoleAPIRead, true, func(tx *sql.Tx) error {
		rows, qerr := tx.QueryContext(ctx, q, args...)
		if qerr != nil {
			return qerr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var l AuditLine
			if qerr = rows.Scan(&l.Seq, &l.At, &l.Actor, &l.ActorKind, &l.Action, &l.TargetKind, &l.TargetID, &l.KG, &l.Outcome, &l.TraceID, &l.Detail); qerr != nil {
				return qerr
			}
			l.At = l.At.UTC()
			out = append(out, l)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, dbErr(err, "read the audit record")
	}
	return out, nil
}

// auditSelect is the statement of a pick and its arguments: every value is an argument, never part of the text.
func auditSelect(p AuditPick) (string, []any) {
	var (
		where []string
		args  []any
	)
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args))))
	}
	for _, f := range []struct{ col, val string }{{"action", p.Action}, {"actor", p.Actor}, {"target_kind", p.TargetKind}, {"target_id", p.TargetID}, {"outcome", p.Outcome}} {
		if f.val != "" {
			add(f.col+" = ?", f.val)
		}
	}
	if !p.Since.IsZero() {
		add("at >= ?", p.Since.UTC())
	}
	if !p.Until.IsZero() {
		add("at < ?", p.Until.UTC())
	}
	if p.BeforeSeq > 0 {
		add("seq < ?", p.BeforeSeq)
	}
	limit := p.Limit
	if limit <= 0 || limit > 10000 {
		limit = 1000
	}
	q := `SELECT seq, at, actor, actor_kind, action, target_kind, target_id, kg, outcome, trace_id, detail::text FROM audit_record`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	return q + " ORDER BY seq DESC LIMIT " + strconv.Itoa(limit), args
}

// Purge deletes the lines older than a moment, which is the retention, and says how many. It is the one way a line leaves, and the one transaction in
// which the table lets a line go.
func (a *AuditTable) Purge(ctx context.Context, before time.Time) (int64, error) {
	sh, err := a.shard()
	if err != nil {
		return 0, err
	}
	var n int64
	err = sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
		if _, qerr := tx.ExecContext(ctx, `SELECT set_config('praxium.audit_purge', 'on', true)`); qerr != nil {
			return qerr
		}
		res, qerr := tx.ExecContext(ctx, `DELETE FROM audit_record WHERE at < $1`, before.UTC())
		if qerr != nil {
			return qerr
		}
		n, qerr = res.RowsAffected()
		return qerr
	})
	if err != nil {
		return 0, dbErr(err, "purge the audit record")
	}
	return n, nil
}
