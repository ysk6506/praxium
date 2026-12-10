package main

import (
	"context"
	"log/slog"
	"math"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
	"github.com/ysk6506/praxium/backend/internal/observe"
)

// What the server forgets of the observability and of the alerts (ADR-0219): the rows of a KG that is gone, and the rows that are older than their retention.

// keepers are what forgets the rows of the observability and of the alerts: the stores that can (observe.Keeper, alert.Keeper), and where the alerts have got to in
// the transitions of the health (the transitions after it are not forgotten).
type keepers struct {
	obs    observe.Keeper
	alerts alert.Keeper
	cursor func(ctx context.Context) (int64, bool, error)
}

// forgetSoon asks the worker to forget the rows of a KG that was deleted.
func (o *observeDesk) forgetSoon(kg string) {
	o.fmu.Lock()
	if o.forget == nil {
		o.forget = map[string]bool{}
	}
	o.forget[kg] = true
	o.fmu.Unlock()
	nudge(o.fwake)
}

// workKeep forgets what has to go (ADR-0219): the rows of the KGs that are asked for as they are deleted, and every keepEvery the rows of any KG that is not
// in the list (a delete that the server did not see, or that came while it was down) and the rows older than their retention.
func (o *observeDesk) workKeep(stop <-chan struct{}) {
	defer close(o.fdone)
	first := time.NewTimer(keepFirst)
	defer first.Stop()
	tick := time.NewTicker(keepEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-first.C:
			o.sweep(stop)
		case <-tick.C:
			o.sweep(stop)
		case <-o.fwake:
			o.fmu.Lock()
			list := make([]string, 0, len(o.forget))
			for kg := range o.forget {
				list = append(list, kg)
			}
			o.forget = map[string]bool{}
			o.fmu.Unlock()
			sort.Strings(list)
			ctx, cancel := o.budget(stop, keepBudget)
			for _, kg := range list {
				o.forgetKG(ctx, kg)
			}
			cancel()
		}
	}
}

// forgetKG forgets the rows of one KG in the observability and in the alerts, and says in the log what it did not.
func (o *observeDesk) forgetKG(ctx context.Context, kg string) {
	if k := o.keepers.obs; k != nil {
		if _, err := k.ForgetKG(ctx, kg); err != nil {
			o.log.Warn("the rows of the observability of a KG that is gone could not be forgotten", slog.String("kg", kg), slog.String("error", err.Error()))
		}
	}
	if k := o.keepers.alerts; k != nil {
		if _, err := k.ForgetKG(ctx, kg); err != nil {
			o.log.Warn("the alerts of a KG that is gone could not be forgotten", slog.String("kg", kg), slog.String("error", err.Error()))
		}
	}
}

// sweep forgets the rows of every KG that is not in the list, and then the rows that are older than the retention.
func (o *observeDesk) sweep(stop <-chan struct{}) {
	ctx, cancel := o.budget(stop, keepBudget)
	defer cancel()
	// The ids the stores hold are read before the list of KGs, so that a KG that is made between the two is in the list and is not taken for gone.
	var kept []string
	for _, f := range []func(context.Context) ([]string, error){o.keepersObsKGs, o.keepersAlertKGs} {
		got, err := f(ctx)
		if err != nil {
			o.log.Warn("the KGs that the observability holds rows of could not be listed", slog.String("error", err.Error()))
			return
		}
		kept = append(kept, got...)
	}
	kgs, err := o.kgs.ListKGs(ctx)
	if err != nil {
		o.log.Warn("the KGs could not be listed to forget what belongs to none", slog.String("error", err.Error()))
		return
	}
	live := make(map[string]bool, len(kgs))
	for _, kg := range kgs {
		live[kg.ID.String()] = true
	}
	done := map[string]bool{}
	for _, kg := range kept {
		if !live[kg] && !done[kg] {
			done[kg] = true
			o.forgetKG(ctx, kg)
		}
	}
	o.prune(ctx)
}

func (o *observeDesk) keepersObsKGs(ctx context.Context) ([]string, error) {
	if o.keepers.obs == nil {
		return nil, nil
	}
	return o.keepers.obs.KGsKept(ctx)
}

func (o *observeDesk) keepersAlertKGs(ctx context.Context) ([]string, error) {
	if o.keepers.alerts == nil {
		return nil, nil
	}
	return o.keepers.alerts.KGsKept(ctx)
}

// prune forgets the rows that are older than the retention, a call after another while the stores say that there are more.
func (o *observeDesk) prune(ctx context.Context) {
	now := o.now()
	if k := o.keepers.obs; k != nil {
		through := o.alertsDoneThrough(ctx)
		o.pruneWhileMore("the rows of the observability that are old could not be forgotten", func() (int64, bool, error) { return k.Prune(ctx, now, o.keep, through) })
	}
	if k := o.keepers.alerts; k != nil {
		o.pruneWhileMore("the alerts that were resolved long ago could not be forgotten", func() (int64, bool, error) { return k.Prune(ctx, now.Add(-alert.DefaultKeepResolved)) })
	}
}

// alertsDoneThrough is the number of the last transition the alerts have done; the transitions after it are not forgotten. The alerts that never ran have nothing to
// read, and a cursor that cannot be read forgets no transition.
func (o *observeDesk) alertsDoneThrough(ctx context.Context) int64 {
	if o.keepers.cursor == nil {
		return math.MaxInt64
	}
	seq, have, err := o.keepers.cursor(ctx)
	switch {
	case err != nil:
		o.log.Warn("the cursor of the alerts could not be read, and the transitions are not forgotten", slog.String("error", err.Error()))
		return 0
	case have:
		return seq
	}
	return math.MaxInt64
}

// pruneWhileMore calls one pruning of a store until the store says there is no more, and says what it removed.
func (o *observeDesk) pruneWhileMore(failed string, prune func() (int64, bool, error)) {
	for {
		n, more, err := prune()
		if err != nil {
			o.log.Warn(failed, slog.String("error", err.Error()))
			return
		}
		if n > 0 {
			o.log.Info("praxium forgot rows that are older than their retention", slog.Int64("rows", n))
		}
		if !more {
			return
		}
	}
}
