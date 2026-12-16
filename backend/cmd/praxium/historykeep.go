package main

import (
	"context"
	"flag"
	"log/slog"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgstore"
)

// The retention of the history of the KGs (ADR-0240): the old versions of the objects and links and the records of change are deleted by age, a round every
// historyEvery, one KG after the other, and each round that deletes something is a line of the log and a line of the audit record.

const (
	defaultHistoryDays     = 365
	defaultLightChangeDays = 7
	// historyFirst is how long after the start the first round is made, historyEvery how often the next ones are, and historyBudget how long one sweep of all the
	// KGs may take (what it did not reach is done by the next one). historyPause is the wait between two batches of deleting.
	historyFirst  = 10 * time.Minute
	historyEvery  = time.Hour
	historyBudget = 10 * time.Minute
	historyPause  = 50 * time.Millisecond
)

// historyOptions are the flags of the retention of the history.
type historyOptions struct {
	// days is -history-retention-days: the old versions and the records of change older than this are deleted (0: kept for ever).
	days int
	// lightDays is -light-change-retention-days: the same for the light changes, which only say what was touched (0: kept for ever).
	lightDays int
}

func addHistoryFlags(fs *flag.FlagSet, o *historyOptions) {
	fs.IntVar(&o.days, "history-retention-days", defaultHistoryDays, "how many days the old versions of objects and links and the records of change are kept; older ones are deleted by the server and cannot be read any more (0: keep for ever)")
	fs.IntVar(&o.lightDays, "light-change-retention-days", defaultLightChangeDays, "how many days the light changes (what was touched, for the next copy and the flapping check) are kept (0: keep for ever)")
}

// checkHistoryFlags refuses a setting that cannot work before anything is opened.
func checkHistoryFlags(o historyOptions) error {
	switch {
	case o.days < 0:
		return kernel.Errorf(kernel.CodeInvalidValue, "-history-retention-days wants 0 or more")
	case o.lightDays < 0:
		return kernel.Errorf(kernel.CodeInvalidValue, "-light-change-retention-days wants 0 or more")
	}
	return nil
}

func (o historyOptions) policy() pgstore.PrunePolicy {
	day := 24 * time.Hour
	return pgstore.PrunePolicy{History: time.Duration(o.days) * day, Light: time.Duration(o.lightDays) * day, Pause: historyPause}
}

// off says that nothing is deleted.
func (o historyOptions) off() bool { return o.days == 0 && o.lightDays == 0 }

// historyStore is what a store that deletes old history gives.
type historyStore interface {
	ListKGs(ctx context.Context) ([]graph.KG, error)
	PruneHistory(ctx context.Context, kg graph.KGID, pol pgstore.PrunePolicy, now time.Time) (pgstore.PruneResult, error)
}

// historyJobs make the rounds of the retention of a server.
type historyJobs struct {
	store historyStore
	opts  historyOptions
	audit access.AuditLog
	clock kernel.Clock
	log   *slog.Logger
}

// historyFor makes the jobs of a store; nil for a store that keeps no history to delete or for settings that delete nothing.
func historyFor(store any, opts historyOptions, audit access.AuditLog, clock kernel.Clock, log *slog.Logger) *historyJobs {
	st, ok := store.(historyStore)
	if !ok || opts.off() {
		return nil
	}
	return &historyJobs{store: st, opts: opts, audit: audit, clock: clock, log: log}
}

// sweep makes the rounds on every KG, and goes on with a KG while its round says that it stopped at its limit, until the budget of the sweep ends. What the rounds
// did to a KG is one line of the log and one of the audit record.
func (j *historyJobs) sweep(ctx context.Context) {
	kgs, err := j.store.ListKGs(ctx)
	if err != nil {
		j.log.Warn("the KGs could not be listed to delete the old history", slog.String("error", err.Error()))
		return
	}
	sort.Slice(kgs, func(a, b int) bool { return kgs[a].ID.String() < kgs[b].ID.String() })
	for _, kg := range kgs {
		j.sweepKG(ctx, kg)
	}
}

// sweepKG makes rounds on a KG until it has nothing more that is due, the sweep is out of time or a round fails, and tells what they did.
func (j *historyJobs) sweepKG(ctx context.Context, kg graph.KG) {
	total := pgstore.PruneResult{Removed: map[string]int64{}}
	var failed error
	for ctx.Err() == nil {
		res, err := j.store.PruneHistory(ctx, kg.ID, j.opts.policy(), j.clock.Now())
		total.History, total.Light, total.Raised, total.More, total.Gone = res.History, res.Light, total.Raised || res.Raised, res.More, res.Gone
		for table, n := range res.Removed {
			total.Removed[table] += n
		}
		if failed = err; err != nil || !res.More || res.Gone {
			break
		}
	}
	n := total.Total()
	switch {
	case failed != nil:
		j.log.Warn("history_pruned: the round of the retention of a KG failed; what is due is deleted by a later round", slog.String("kg", kg.ID.String()),
			slog.Int64("removed", n), slog.String("error", failed.Error()))
	case n > 0 || total.Raised:
		j.log.Info("history_pruned", slog.String("kg", kg.ID.String()), slog.Int64("history_floor", total.History), slog.Int64("light_floor", total.Light),
			slog.Int64("removed", n), slog.Bool("more", total.More))
	}
	if n > 0 {
		j.told(ctx, kg, total, failed != nil)
	}
}

// told writes the line of the audit record for a round that deleted rows, also for one that failed after it had.
func (j *historyJobs) told(ctx context.Context, kg graph.KG, res pgstore.PruneResult, partial bool) {
	if j.audit == nil {
		return
	}
	detail := map[string]any{"history_floor": res.History, "light_floor": res.Light, "removed": res.Removed, "removed_total": res.Total(),
		"history_days": j.opts.days, "light_change_days": j.opts.lightDays}
	if partial {
		detail["partial"] = true
	}
	entry := access.AuditEntry{At: j.clock.Now(), Actor: auditSystem.ID, Action: access.ActionHistoryPruned, TargetKind: "kg", TargetID: kg.ID.String(), Outcome: access.OutcomeOK, Detail: detail}
	if err := j.audit.Append(context.WithoutCancel(ctx), entry); err != nil {
		j.log.Error("praxium could not write that it deleted old history", slog.String("kg", kg.ID.String()), slog.String("error", err.Error()))
	}
}

// start makes the first sweep after historyFirst and the next ones every historyEvery until the context ends. The function it gives stops them and waits for the sweep that runs.
func (j *historyJobs) start(ctx context.Context, first, every time.Duration) func() {
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTimer(first)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				sweepCtx, cancel := context.WithTimeout(ctx, historyBudget)
				j.sweep(sweepCtx)
				cancel()
				t.Reset(every)
			}
		}
	}()
	return func() {
		stop()
		<-done
	}
}

// startHistoryKeep starts the rounds of a server; the function it gives stops them. It says in the log how long the history is kept.
func startHistoryKeep(ctx context.Context, j *historyJobs, opts historyOptions, log *slog.Logger) func() {
	log.Info("praxium keeps the history", slog.Int("history_retention_days", opts.days), slog.Int("light_change_retention_days", opts.lightDays),
		slog.Bool("deleting", j != nil))
	if j == nil {
		return func() {}
	}
	return j.start(ctx, historyFirst, historyEvery)
}

// retentionOf is what the server-info says of the retention: the periods and what the rounds did to each KG (nil for a store that deletes none).
func retentionOf(store any, opts historyOptions) func(context.Context) (*httpapi.Retention, error) {
	st, ok := store.(interface {
		Retention(context.Context) ([]pgstore.KGRetention, error)
	})
	if !ok {
		return func(context.Context) (*httpapi.Retention, error) { return nil, nil }
	}
	return func(ctx context.Context) (*httpapi.Retention, error) {
		rows, err := st.Retention(ctx)
		if err != nil {
			return nil, err
		}
		out := &httpapi.Retention{HistoryDays: opts.days, LightChangeDays: opts.lightDays, KGs: make([]httpapi.KGRetention, 0, len(rows))}
		for _, r := range rows {
			out.KGs = append(out.KGs, httpapi.KGRetention{KG: r.KG.String(), Name: r.Name, HistoryFloor: r.HistoryFloor, LightFloor: r.LightFloor,
				HistoryFloorAt: r.HistoryFloorAt, LastRunAt: r.LastRunAt, LastOKAt: r.LastOKAt, LastError: r.LastError, Removed: r.Removed, RemovedTotal: r.RemovedTotal})
		}
		return out, nil
	}
}
