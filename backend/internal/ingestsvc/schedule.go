package ingestsvc

import (
	"context"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The schedules of the sources (ADR-0183, REQ-121, REQ-124): a source whose definition has a schedule is run by the server every so often.
// The record of runs is the truth: a run is due when the newest run of the source, whoever started it, began longer ago than the interval
// and no run of it is going on, so a server that starts again, or a second server, starts nothing twice (a source has one open run, and
// the second start is refused). A run a schedule starts and a safeguard stops waits for a person to confirm it. Runs of a schedule that
// come to nothing SchedulePause times in a row pause the schedule, so that a source nobody mends is not read again and again; a run that
// a person starts (any outcome) starts it again.

// scheduleOf is the schedule of a source as the runs it had last say it stands (recent is newest first, at most SchedulePause runs).
func scheduleOf(src ingest.Source, recent []ingest.RunRecord) *SourceSchedule {
	sc := &SourceSchedule{Every: src.Schedule.EveryDuration(), Apply: src.Schedule.Apply}
	if sc.Apply == "" {
		sc.Apply = "auto"
	}
	if schedulePaused(recent) {
		sc.Paused = true
		return sc
	}
	if len(recent) > 0 && recent[0].Stage.Over() {
		sc.NextAt = recent[0].StartedAt.Add(sc.Every)
	}
	return sc
}

// schedulePaused says that the last SchedulePause runs of the source were all started by a schedule and came to nothing.
func schedulePaused(recent []ingest.RunRecord) bool {
	if len(recent) < SchedulePause {
		return false
	}
	for _, r := range recent[:SchedulePause] {
		if r.Trigger != ingest.TriggerSchedule || (r.Stage != ingest.RunCanceled && r.Stage != ingest.RunFailed) {
			return false
		}
	}
	return true
}

// RunSchedules looks once at every source that has a schedule and starts the runs that are due. It gives the ids of the sources it
// started a run of. A source whose run cannot be started now (a KG whose definitions are ahead, a reader that cannot be made) is passed
// over and tried again at the next look.
func (s *Service) RunSchedules(ctx context.Context) ([]string, error) {
	if err := s.open(); err != nil {
		return nil, err
	}
	defined, err := s.defined(ctx)
	if err != nil {
		return nil, err
	}
	kg := s.cfg.ScheduleKG
	if kg == "" {
		kg = graph.MainAlias
	}
	var started []string
	for _, src := range defined {
		if src.Schedule == nil || src.Disabled {
			continue
		}
		recent, err := s.cfg.Store.ListRuns(ctx, ingest.RunFilter{Source: src.ID, Limit: SchedulePause})
		if err != nil {
			return started, err
		}
		if !s.due(src, recent) {
			continue
		}
		mode, reason := ingest.ApplyAutomatic, ""
		if src.Schedule.Apply == "after_review" {
			mode, reason = ingest.ApplyAfterConfirmation, ingest.ApplyReasonSchedule
		}
		no, err := s.startRun(ctx, runStart{kg: kg, source: src.ID, mode: mode, reason: reason, trigger: ingest.TriggerSchedule})
		if err != nil {
			s.cfg.Log.Warn("praxium could not start the run a schedule asks for", slog.String("source", src.ID), slog.String("error", err.Error()))
			continue
		}
		s.cfg.Log.Info("praxium started the run of a schedule", slog.Int64("run", no), slog.String("source", src.ID))
		started = append(started, src.ID)
	}
	return started, nil
}

// due says that the source is to be run now by its schedule.
func (s *Service) due(src ingest.Source, recent []ingest.RunRecord) bool {
	if len(recent) == 0 {
		return true
	}
	if !recent[0].Stage.Over() || schedulePaused(recent) {
		return false
	}
	return !s.cfg.Clock.Now().Before(recent[0].StartedAt.Add(src.Schedule.EveryDuration()))
}

// runSchedules looks for due schedules every ScheduleTick until the service is closed.
func (s *Service) runSchedules() {
	defer s.wg.Done()
	t := time.NewTicker(s.cfg.ScheduleTick)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		if _, err := s.RunSchedules(s.ctx); err != nil && s.ctx.Err() == nil {
			s.cfg.Log.Warn("praxium could not look at the schedules of the sources", slog.String("error", err.Error()))
		}
	}
}
