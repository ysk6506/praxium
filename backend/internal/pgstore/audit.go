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

// AuditPick picks lines: a field that is set must be equal, a list that is not empty gives the values one of which the field must have, and ActionPrefix is
// what the action begins with. The newest come first, at most Limit.
type AuditPick struct {
	Action, Actor, TargetKind, TargetID, Outcome string
	Actions, Actors, TargetKinds, TargetIDs      []string
	Outcomes                                     []string
	ActionPrefix                                 string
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
	// a line is written with the connections kept for the audit when the server has them (ADR-0220): the read of a caller waits for its line, and the
	// runs that hold the write pool must not leave it without
	err = sh.pool.TxOn(ctx, sh.pool.AuditKind(), RoleApplier, false, func(tx *sql.Tx) error {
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

// inList is `col IN ($n, ...)` for the values, which are added to the arguments.
func inList(col string, vals []string, args []any) (string, []any) {
	marks := make([]string, len(vals))
	for i, v := range vals {
		args = append(args, v)
		marks[i] = "$" + strconv.Itoa(len(args))
	}
	return col + " IN (" + strings.Join(marks, ", ") + ")", args
}

// likeEscape makes text a literal part of a pattern of LIKE with the escape character backslash.
var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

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
	for _, f := range []struct {
		col  string
		vals []string
	}{{"action", p.Actions}, {"actor", p.Actors}, {"target_kind", p.TargetKinds}, {"target_id", p.TargetIDs}, {"outcome", p.Outcomes}} {
		if len(f.vals) > 0 {
			var cond string
			cond, args = inList(f.col, f.vals, args)
			where = append(where, cond)
		}
	}
	if p.ActionPrefix != "" {
		// the column is of the collation C, so a pattern that begins with text is a range of the index of the action
		add(`action LIKE ? ESCAPE '\'`, likeEscape.Replace(p.ActionPrefix)+"%")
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

// The size of the work of the retention. One transaction of the writer has 60 seconds (ADR-0188), and a delete of every old line in one statement is
// passed that when many have piled up (each line goes through the guard of the table and four indexes), so the lines go in batches, each in a transaction
// of its own, and one call stops after so many batches; the work that is left is done by the next call (ADR-0209). They are variables so that a test can
// make a small table long.
var (
	purgeBatch      = 10000
	purgeMaxBatches = 500
)

// Purge deletes the lines older than a moment, which is the retention, and says how many. It is the one way a line leaves, and the one transaction in
// which the table lets a line go. The lines go oldest first in batches of purgeBatch, each batch in a transaction of its own, so that no transaction is
// near the time limit of the writer and what was deleted stays deleted when a later batch fails (the count is of what was deleted, with the error). A
// call stops after purgeMaxBatches batches: when it deleted a whole number of them there may be more, and the next call goes on. A context that ends
// stops it between two batches.
func (a *AuditTable) Purge(ctx context.Context, before time.Time) (int64, error) {
	sh, err := a.shard()
	if err != nil {
		return 0, err
	}
	var total int64
	for range purgeMaxBatches {
		if err := ctx.Err(); err != nil {
			return total, dbErr(err, "purge the audit record")
		}
		var n int64
		err = sh.tx(ctx, RoleApplier, false, func(tx *sql.Tx) error {
			if _, qerr := tx.ExecContext(ctx, `SELECT set_config('praxium.audit_purge', 'on', true)`); qerr != nil {
				return qerr
			}
			res, qerr := tx.ExecContext(ctx, `DELETE FROM audit_record WHERE seq IN (SELECT seq FROM audit_record WHERE at < $1 ORDER BY seq LIMIT $2)`,
				before.UTC(), purgeBatch)
			if qerr != nil {
				return qerr
			}
			n, qerr = res.RowsAffected()
			return qerr
		})
		if err != nil {
			return total, dbErr(err, "purge the audit record")
		}
		total += n
		if n < int64(purgeBatch) {
			break
		}
	}
	return total, nil
}

// PurgeLeft says whether a call of Purge that deleted n lines may have left old lines behind: it stopped at its limit, not for want of lines.
func (a *AuditTable) PurgeLeft(n int64) bool {
	return n > 0 && n >= int64(purgeBatch)*int64(purgeMaxBatches)
}
