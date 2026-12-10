package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The durable audit record and what keeps it (ADR-0194 8, 9, 10): the flags of the retention and of the age of secrets, the table of the PostgreSQL store
// as the port of the unit of access, the fallback of the stores that are for development, and the daily jobs of a server.

// Defaults of the audit settings.
const (
	defaultAuditRetentionDays = 1095
	defaultSecretRotationDays = 90
)

// auditOptions are the flags of the audit record.
type auditOptions struct {
	// retentionDays is -audit-retention-days: lines older than this are deleted by the server, and that deletion is a line of the record (0: keep every line).
	retentionDays int
	// rotationDays is -secret-rotation-days: the age at which the version in use of a secret is due to be changed (0: the age is not watched).
	rotationDays int
}

func addAuditFlags(fs *flag.FlagSet, o *auditOptions) {
	fs.IntVar(&o.retentionDays, "audit-retention-days", defaultAuditRetentionDays, "how many days a line of the audit record is kept; the server deletes older lines once a day and writes that to the record (0: keep every line)")
	fs.IntVar(&o.rotationDays, "secret-rotation-days", defaultSecretRotationDays, "the age in days at which the version in use of a secret is due to be changed; the list of secrets shows it and the audit record gets a line (0: not watched)")
}

// checkAuditFlags refuses a setting that cannot work before anything is opened.
func checkAuditFlags(o serveOptions) error {
	switch {
	case o.audit.retentionDays < 0:
		return kernel.Errorf(kernel.CodeInvalidValue, "-audit-retention-days wants 0 or more")
	case o.audit.rotationDays < 0:
		return kernel.Errorf(kernel.CodeInvalidValue, "-secret-rotation-days wants 0 or more")
	}
	if s := strings.ToLower(strings.TrimSpace(o.mcp.maxSensitivity)); s != "" && !access.Grade(s).Valid() {
		return kernel.Errorf(kernel.CodeInvalidValue, "-mcp-max-sensitivity is open, restricted or confidential, not %q", o.mcp.maxSensitivity)
	}
	return nil
}

// auditTable is what a store that keeps the audit record gives.
type auditTable interface{ Audit() *pgstore.AuditTable }

// pgAudit is the audit record in the database: the table of the store as the port of the unit of access (pgstore does not import access).
type pgAudit struct {
	t     *pgstore.AuditTable
	clock kernel.Clock
}

var (
	_ access.AuditLog    = (*pgAudit)(nil)
	_ access.AuditPurger = (*pgAudit)(nil)
)

func (a *pgAudit) Append(ctx context.Context, e access.AuditEntry) error {
	at := e.At
	if at.IsZero() {
		at = a.clock.Now()
	}
	detail, err := json.Marshal(access.CleanDetail(e.Detail))
	if err != nil {
		return kernel.Wrap(kernel.CodeInvalidValue, err, "the detail of an audit line is not JSON")
	}
	if len(detail) == 0 || string(detail) == "null" {
		detail = []byte("{}")
	}
	return a.t.Append(ctx, pgstore.AuditLine{At: at.UTC(), Actor: e.Actor, ActorKind: e.ActorKind, Action: e.Action, TargetKind: e.TargetKind, TargetID: e.TargetID,
		KG: e.KG, Outcome: e.Outcome, TraceID: e.TraceID, Detail: string(detail)})
}

func (a *pgAudit) Query(ctx context.Context, q access.AuditQuery) ([]access.AuditEntry, error) {
	lines, err := a.t.Query(ctx, pgstore.AuditPick{Action: q.Action, Actor: q.Actor, TargetKind: q.TargetKind, TargetID: q.TargetID, Outcome: q.Outcome,
		Actions: q.Actions, Actors: q.Actors, TargetKinds: q.TargetKinds, TargetIDs: q.TargetIDs, Outcomes: q.Outcomes, ActionPrefix: q.ActionPrefix,
		Since: q.Since, Until: q.Until, BeforeSeq: q.BeforeSeq, Limit: q.Limit})
	if err != nil {
		return nil, err
	}
	out := make([]access.AuditEntry, 0, len(lines))
	for _, l := range lines {
		e := access.AuditEntry{Seq: l.Seq, At: l.At, Actor: l.Actor, ActorKind: l.ActorKind, Action: l.Action, TargetKind: l.TargetKind, TargetID: l.TargetID,
			KG: l.KG, Outcome: l.Outcome, TraceID: l.TraceID, Detail: map[string]any{}}
		if l.Detail != "" {
			_ = json.Unmarshal([]byte(l.Detail), &e.Detail)
		}
		out = append(out, e)
	}
	return out, nil
}

func (a *pgAudit) Purge(ctx context.Context, before time.Time) (int64, error) {
	return a.t.Purge(ctx, before)
}

// PurgeLeft says that a call of Purge that deleted n lines stopped at its limit, and there may be more to delete.
func (a *pgAudit) PurgeLeft(n int64) bool { return a.t.PurgeLeft(n) }

// auditLogFor gives the audit record of a server: the table of the database when the store has one, else a record in memory that the start says is
// not durable (the memory and file stores are for development, ADR-0080).
func auditLogFor(store graph.Store, d wiring, log *slog.Logger) access.AuditLog {
	if st, ok := store.(auditTable); ok {
		return &pgAudit{t: st.Audit(), clock: d.clock}
	}
	log.Warn("praxium keeps the audit record in memory: it is gone when the server stops (use -store postgres for a record that stays)")
	return access.NewMemoryAuditLog(0, d.clock.Now)
}

// auditSystem is who writes the lines the server itself causes: the retention, the sweep of the age of secrets.
var auditSystem = access.Subject{ID: "(system)"}

// auditJobs are the daily jobs of the audit record: the retention, and the sweep of the secrets whose version is due to be changed.
type auditJobs struct {
	audit access.AuditLog
	opts  auditOptions
	clock kernel.Clock
	log   *slog.Logger
	// secrets lists the secrets of the sources; nil when the server does not serve them.
	secrets httpapi.SecretAdmin

	mu   sync.Mutex
	told map[string]string // secret id -> the day (UTC) a line was written for its state
}

// runOnce does the work of one day: purge what is past the retention and write one line for each secret that is due soon or overdue.
func (j *auditJobs) runOnce(ctx context.Context) {
	j.purge(ctx)
	j.sweepSecrets(ctx)
}

// purge deletes the lines past the retention. A call of the store deletes a bounded number of them, in batches (ADR-0209): while it says that it stopped at
// its limit the job calls it again, and what it could not delete (the context ended, a batch failed) is left for the next day. A line that says what was
// deleted is written for each call that deleted some, also for one that failed after it had.
func (j *auditJobs) purge(ctx context.Context) {
	p, ok := j.audit.(access.AuditPurger)
	if !ok || j.opts.retentionDays <= 0 {
		return
	}
	more, _ := j.audit.(interface{ PurgeLeft(n int64) bool })
	before := j.clock.Now().AddDate(0, 0, -j.opts.retentionDays)
	for ctx.Err() == nil {
		n, err := p.Purge(ctx, before)
		if n > 0 {
			j.purged(ctx, n, before, err != nil)
		}
		if err != nil {
			j.log.Error("praxium could not delete the old lines of the audit record; it goes on with the next run", slog.String("error", err.Error()),
				slog.Int64("deleted", n))
			return
		}
		if more == nil || !more.PurgeLeft(n) {
			return
		}
	}
}

// purged writes the line that says how many old lines a call of the retention deleted.
func (j *auditJobs) purged(ctx context.Context, n int64, before time.Time, partial bool) {
	entry := access.AuditEntry{At: j.clock.Now(), Actor: auditSystem.ID, Action: access.ActionAuditPurged, TargetKind: "audit_record", Outcome: access.OutcomeOK,
		Detail: map[string]any{"deleted": n, "before": before.UTC().Format(time.RFC3339), "retention_days": j.opts.retentionDays}}
	if partial {
		entry.Detail["partial"] = true
	}
	if err := j.audit.Append(context.WithoutCancel(ctx), entry); err != nil {
		j.log.Error("praxium could not write that it deleted old lines of the audit record", slog.String("error", err.Error()))
	}
}

// sweepSecrets writes a line for each secret that is due soon or overdue, once a day for each state, so that the record shows the reminder without
// a line a minute. No value is read: the age comes from the list of the versions.
func (j *auditJobs) sweepSecrets(ctx context.Context) {
	if j.secrets == nil || j.opts.rotationDays <= 0 {
		return
	}
	list, err := j.secrets.List(ctx)
	if err != nil {
		j.log.Warn("praxium could not read the secrets to see which are due to be changed", slog.String("error", err.Error()))
		return
	}
	now := j.clock.Now()
	day := now.UTC().Format("2006-01-02")
	for _, m := range list {
		state, due := httpapi.RotationState(m, j.opts.rotationDays, now)
		if state != "due_soon" && state != "overdue" {
			continue
		}
		key := state + "@" + day
		j.mu.Lock()
		if j.told == nil {
			j.told = map[string]string{}
		}
		seen := j.told[m.ID] == key
		j.told[m.ID] = key
		j.mu.Unlock()
		if seen {
			continue
		}
		entry := access.AuditEntry{At: now, Actor: auditSystem.ID, Action: access.ActionSecretRotationDue, TargetKind: "secret", TargetID: m.ID, Outcome: access.OutcomeOK,
			Detail: map[string]any{"state": state, "due_at": due.UTC().Format(time.RFC3339), "version": m.Version, "rotation_days": j.opts.rotationDays}}
		if err := j.audit.Append(ctx, entry); err != nil {
			j.log.Error("praxium could not write that a secret is due to be changed", slog.String("secret_id", m.ID), slog.String("error", err.Error()))
		}
	}
}

// start runs the jobs once now and then once a day until the context ends. The function it gives waits for the job that runs.
func (j *auditJobs) start(ctx context.Context, every <-chan time.Time) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		j.runOnce(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-every:
				j.runOnce(ctx)
			}
		}
	}()
	return func() { <-done }
}

// startAuditJobs starts the daily jobs of a server: once now, then every day, until the context ends. The ticker is the process's own and not the wiring's:
// the ticks the wiring gives are the ones the definitions are followed at, and a test that drives them must not feed these jobs. It returns the function that
// stops them and waits for the job that runs.
func startAuditJobs(ctx context.Context, j *auditJobs) func() {
	if j == nil || j.audit == nil {
		return func() {}
	}
	t := time.NewTicker(24 * time.Hour)
	wait := j.start(ctx, t.C)
	return func() {
		t.Stop()
		wait()
	}
}

// auditAppend writes a line of the record for something the server did with no caller to answer to; a failure is logged, never silent.
func auditAppend(ctx context.Context, log *slog.Logger, a access.AuditLog, e access.AuditEntry) error {
	if a == nil {
		return nil
	}
	if err := a.Append(ctx, e); err != nil {
		log.Error("praxium could not write a line of the audit record", slog.String("action", e.Action), slog.String("error", err.Error()))
		return fmt.Errorf("the audit record could not be written: %w", err)
	}
	return nil
}

// keepControl gives the served store what the grants, the holds and the audit record of the server stand on: the audit record of the kit, the store of
// the controls (the identity store of the kit, else one in memory), the holds of the sources and the daily jobs (ADR-0194).
func (s *servedStore) keepControl(kit authKit, opts auditOptions, d wiring, log *slog.Logger) {
	s.audit = kit.audit
	if s.control = kit.control; s.control == nil {
		s.control = identity.NewMemoryStore()
	}
	s.holds = newHoldBook(s.control, d.clock)
	s.jobs = &auditJobs{audit: kit.audit, opts: opts, clock: d.clock, log: log}
}

// offerControl gives the server the ports of the grants, the audit record and the holds of the sources, and the jobs the secrets they read.
func (s servedStore) offerControl(cfg *httpapi.Config, kit authKit, opts auditOptions) {
	cfg.Grants, cfg.Audit, cfg.SecretRotationDays = kit.grants, kit.audit, opts.rotationDays
	if kit.grants == nil { // a typed nil pointer in the interface would pass for a port
		cfg.Grants = nil
	}
	if s.holds != nil {
		cfg.SourceHolds = s.holds
	}
	if s.jobs != nil {
		s.jobs.secrets = cfg.Secrets
	}
}

// holdFunc is the question the runs ask before a source is used: is it held (nil: no source is held).
func (s servedStore) holdFunc() func(string) bool {
	if s.holds == nil {
		return nil
	}
	return s.holds.Held
}
