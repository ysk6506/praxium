package ingestsvc

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The take-over of the runs when a server starts (ADR-0134): every run that is not over and that this server may take now, by AcquireRun's
// rule (its own owner at once, another's once its lease has run out), is driven again from where its record says it stands. A run whose
// definitions changed is ended by the runner (D11); the service gives it the definitions as they are now.

// Resume takes the runs over in the background, so that the server answers while it does. It does nothing once the service is closed.
func (s *Service) Resume() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		taken, err := s.TakeOver(s.ctx)
		if err != nil && s.ctx.Err() == nil {
			s.cfg.Log.Warn("praxium could not take over every run it may", slog.Int("taken", len(taken)), slog.String("cause", ingest.CauseText(err)))
		} else {
			s.cfg.Log.Info("praxium took over the runs it may", slog.Int("taken", len(taken)), slog.String("owner", s.cfg.Owner))
		}
		s.retake()
	}()
}

// retake takes the runs over again every RetakeTick until the service is closed (ADR-0238). A run the runner left where it is (the cleaning or the
// volatile values failed, the gate did not open in time) is driven by no one after the call that left it, and until now only the next start of the server took
// it over, while the open run it is stopped the next start of its source. Each try that fails tells its cause to the log, as any run does.
func (s *Service) retake() {
	if s.cfg.RetakeTick <= 0 {
		return
	}
	t := time.NewTicker(s.cfg.RetakeTick)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		taken, err := s.TakeOver(s.ctx)
		switch {
		case err != nil && s.ctx.Err() == nil:
			s.cfg.Log.Warn("praxium could not take over again the runs that were left", slog.Int("taken", len(taken)), slog.String("cause", ingest.CauseText(err)))
		case len(taken) > 0:
			s.cfg.Log.Info("praxium took over again runs that were left where they were", slog.Int("taken", len(taken)))
		}
	}
}

// TakeOver takes over every run this server may take now and drives each, and gives the ones it took. A run another server took in the
// meantime, or that ended, is passed over. A run that cannot be driven by the definitions as they are now (none of its source, none that
// compiles, no reader) ends as failed when it has not been applied (receiving or computing); a later one is left for the next try, since
// what it applied is not undone (ADR-0129 decision 9).
func (s *Service) TakeOver(ctx context.Context) ([]RunID, error) {
	nos, err := s.cfg.Store.RunsToTakeOver(ctx, s.cfg.Owner)
	if err != nil {
		return nil, err
	}
	taken := []RunID{}
	for _, no := range nos {
		if s.isDriven(no) {
			continue
		}
		ok, err := s.takeOne(ctx, no)
		if err != nil {
			return taken, err
		}
		if ok {
			taken = append(taken, no)
		}
	}
	return taken, nil
}

func (s *Service) isDriven(no int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.driven[no] != nil
}

// takeOne takes a run over and drives it; ok says it is driven.
func (s *Service) takeOne(ctx context.Context, no int64) (bool, error) {
	rec, err := s.cfg.Store.ReadRun(ctx, no)
	if err != nil {
		return false, passOver(err)
	}
	if rec.Stage == ingest.RunAwaitingConfirmation {
		return false, nil // it waits for a person, in the record, and no server drives it until it is confirmed (ADR-0183)
	}
	lease, err := s.cfg.Store.AcquireRun(ctx, no, s.cfg.Owner, RunTerm)
	if err != nil {
		return false, passOver(err)
	}
	j, err := s.resumeJob(ctx, rec)
	if err != nil {
		return false, s.notResumed(ctx, lease, rec, err)
	}
	if err := s.keepSet(ctx, j, lease); err != nil {
		_ = j.setup.Close()
		return false, passOver(err)
	}
	j.lease, j.accept, j.unwatched = lease, rec.Accept, unwatchedTrigger(rec.Trigger)
	s.cfg.Log.Info("praxium took over a run", slog.Int64("run", no), slog.String("stage", string(rec.Stage)), slog.String("source", rec.Source))
	return true, s.launch(j)
}

// keepSet keeps the set a run that is taken over reads by now, the one of the setup this server gave it (ADR-0162): the moves of the
// definitions of its KG then see it as a run of that set, and do not wait for it as for a run of the set it was opened with. Sources that
// hold no set keep none.
func (s *Service) keepSet(ctx context.Context, j *job, lease ingest.RunLease) error {
	if j.held == nil || j.set.Hash == (kernel.Hash{}) {
		return nil
	}
	return s.cfg.Store.KeepRunSet(ctx, lease, j.set.No, j.set.Hash)
}

// passOver is nil for a run that is not this server's to take any more (another server holds it or took it since, it ended, it is gone).
func passOver(err error) error {
	switch kernel.CodeOf(err) {
	case ingest.CodeRunHeld, ingest.CodeRunLeaseLost, ingest.CodeRunStage, kernel.CodeNotFound:
		return nil
	}
	return err
}

// resumeJob makes the job of a run that is taken over, by the definitions as they are now.
func (s *Service) resumeJob(ctx context.Context, rec ingest.RunRecord) (*job, error) {
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		return nil, err
	}
	j, err := s.resumeWith(ctx, setup, rec)
	if err != nil {
		_ = setup.Close()
	}
	return j, err
}

func (s *Service) resumeWith(ctx context.Context, setup Setup, rec ingest.RunRecord) (*job, error) {
	if planOf(plansFor(setup, rec.Source), rec.Source) == nil {
		return nil, kernel.Errorf(ingest.CodeDefinitionsChanged, "the definitions have no source %q any more", rec.Source)
	}
	var via *readVia
	if rec.Trigger == ingest.TriggerDecision {
		via = &readVia{reader: ingest.NewEventReader(nil)} // it reads no source (recompute.go)
	}
	if ofMemoryTrigger(rec.Trigger) {
		if via = s.viaOf(rec.No); via == nil {
			var err error
			if via, err = s.loadVia(ctx, rec.No); err != nil {
				return nil, err
			}
			s.keepVia(ctx, rec.No, via)
		}
	}
	reader, err := via.readerOf(setup, rec.Source)
	if err != nil {
		return nil, err
	}
	j, err := s.jobFor(ctx, setup, rec.KG, rec.Source, reader)
	if j != nil {
		j.decision = rec.Trigger == ingest.TriggerDecision
	}
	return j, err
}

// notResumed ends a run that cannot be driven, when nothing of it is applied; a later one is left where it is.
func (s *Service) notResumed(ctx context.Context, lease ingest.RunLease, rec ingest.RunRecord, cause error) error {
	s.cfg.Log.Warn("praxium cannot drive a run it took over", slog.Int64("run", rec.No), slog.String("stage", string(rec.Stage)), slog.String("error", ingest.CauseText(cause)))
	if rec.Stage != ingest.RunReceiving && rec.Stage != ingest.RunComputing {
		s.report(rec.No, ingest.FlowResult{Left: ingest.LeftStuck}, cause)
		return nil
	}
	class := ClassOf(cause)
	_, code := ingest.ClassifyRunError(cause)
	end := ingest.RunEnd{Stage: ingest.RunFailed, Class: class, Code: code, Reason: reasonOf(class), Cause: ingest.CauseText(cause)}
	if errors.As(cause, new(lostRows)) {
		// the sender reads this in the state of the run: it is the one place that tells it the rows it was answered for are gone
		end.Code, end.Reason = string(CodeRowsLost), "the rows of this run are gone (the server that held them went down before they were kept): send them again"
	}
	if err := s.cfg.Store.EndRunEmptied(ctx, lease, end); err != nil {
		return passOver(err)
	}
	s.finishVia(rec.No)
	shown := end
	shown.Cause = ""
	s.report(rec.No, ingest.FlowResult{End: shown, Cause: end.Cause}, cause)
	return nil
}

// reasonOf is the words a run that could not be driven keeps: the meaning of its class, since the words of the error may name a file or
// a value of a source.
func reasonOf(class ingest.EndClass) string {
	switch class {
	case ingest.EndConfig:
		return "a definition or a setting is not one the run can go on with: fix it and run again"
	case ingest.EndTransient:
		return "the trouble may pass: run again"
	}
	return "the product met a state it cannot be in"
}
