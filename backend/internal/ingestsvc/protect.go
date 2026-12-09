package ingestsvc

import (
	"context"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// What keeps a source from being asked too much (REQ-112, REQ-174): the windows of its definition, the breaker that leaves a source alone
// after it failed again and again, and the check of every source from time to time, which tells a source that is down before a run does.

// ConnectionState is how the last check of a source's connection came out.
type ConnectionState struct {
	CheckedAt time.Time
	Kind      ingest.CheckKind
	Message   string
}

// mayReach says whether a source may be reached now: inside its windows, and not cut off by its breaker.
func (s *Service) mayReach(src ingest.Source) error {
	if s.cfg.Hold != nil && s.cfg.Hold(src.ID) {
		return kernel.Errorf(CodeSourceHeld, "the source %q is on hold: an operator stopped it, and lets it go again", src.ID)
	}
	now := s.cfg.Clock.Now()
	if !ingest.InWindows(src.Windows, now) {
		return kernel.Errorf(CodeOutsideWindow, "the source %q may be read only in its windows, and it is not in one now", src.ID)
	}
	if until, open := s.breaker.Open(src.ID, now); open {
		return kernel.Errorf(CodeBreakerOpen, "the source %q failed again and again and is left alone until %s", src.ID, until.UTC().Format(time.RFC3339))
	}
	return nil
}

// BreakerOpenUntil says when a source that is cut off is let through again; ok is false for a source that is not cut off.
func (s *Service) BreakerOpenUntil(source string) (time.Time, bool) {
	return s.breaker.Open(source, s.cfg.Clock.Now())
}

// settle tells the breaker how a run came out: a success closes it and a failure counts. A run that was canceled, discarded or left says
// nothing of the source.
func (s *Service) settle(source string, res ingest.FlowResult, err error) {
	if source == "" || err != nil {
		return
	}
	switch res.End.Stage {
	case ingest.RunSucceeded:
		s.breaker.Record(source, true, s.cfg.Clock.Now())
	case ingest.RunFailed:
		s.breaker.Record(source, false, s.cfg.Clock.Now())
	}
}

// Connection is how the last check of a source came out, when there was one.
func (s *Service) Connection(source string) (ConnectionState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.health[source]
	return c, ok
}

// CheckSources checks the connection of every source of the definitions that a server reads, the first dataset that gives rows of its
// own, once: a source outside its windows or cut off by its breaker is left alone, and the result of each check is kept and counted by the
// breaker (a source that fails the checks is cut off, and one that works again is let through). It reads no more than a check does.
func (s *Service) CheckSources(ctx context.Context) {
	setup, err := s.cfg.Sources.Begin(ctx)
	if err != nil {
		s.cfg.Log.Warn("praxium could not begin the check of the sources", slog.String("error", err.Error()))
		return
	}
	defer func() { _ = setup.Close() }()
	for _, plan := range setup.Plans() {
		src := plan.Source
		if ctx.Err() != nil {
			return
		}
		now := s.cfg.Clock.Now()
		if src.Disabled || !ingest.InWindows(src.Windows, now) {
			continue
		}
		if ok, _ := s.breaker.Allow(src.ID, now); !ok {
			continue
		}
		s.checkOne(ctx, setup, src)
	}
}

func (s *Service) checkOne(ctx context.Context, setup Setup, src ingest.Source) {
	var ds *ingest.Dataset
	for i := range src.Datasets {
		if src.Datasets[i].Collect == nil || *src.Datasets[i].Collect {
			ds = &src.Datasets[i]
			break
		}
	}
	if ds == nil {
		return
	}
	reader, err := setup.Reader(src.ID)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	res := reader.Check(ctx, src.ID, *ds)
	now := s.cfg.Clock.Now()
	s.mu.Lock()
	s.health[src.ID] = ConnectionState{CheckedAt: now, Kind: res.Kind, Message: res.Message}
	s.mu.Unlock()
	s.breaker.Record(src.ID, res.Kind == ingest.CheckOK, now)
	s.cfg.Log.Info("praxium checked the connection of a source", slog.String("source", src.ID), slog.String("kind", string(res.Kind)))
}

// CheckTimeout is how long the check of one source may take.
const CheckTimeout = 60 * time.Second

// CheckEvery checks the sources every interval until the service is closed (a first check after the first interval). It is meant to be
// started once, by the server; the checks are of the server's own, and every server of a group does its own.
func (s *Service) CheckEvery(interval time.Duration) {
	if interval <= 0 {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-t.C:
				s.CheckSources(s.ctx)
			}
		}
	}()
}
