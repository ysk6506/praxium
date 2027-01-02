package ingestsvc

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// How the service drives a run (ADR-0134): a goroutine for each run, a place among MaxRunning, the runner with the server's context and the
// person's cancel, and a watcher that reads the cancel any server asked for and renews the lease of a run while it waits for its place.

// launch drives the job on a goroutine of its own. A closed service drives nothing: the run is left for the next server.
func (s *Service) launch(j *job) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = j.setup.Close()
		return kernel.Errorf(CodeServiceClosed, "the server is going down: the run %s is left for the next server", kernel.RunRef(j.lease.No))
	}
	d := &driven{cancel: make(chan struct{})}
	s.driven[j.lease.No] = d
	s.wg.Add(1)
	s.mu.Unlock()
	go s.drive(j, d)
	return nil
}

// drive waits for a place and runs the job to its end, or until it is left.
func (s *Service) drive(j *job, d *driven) {
	defer s.wg.Done()
	defer s.forget(j, d)
	watch, stopWatch := context.WithCancel(s.ctx)
	waiting := &atomic.Bool{}
	waiting.Store(true)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		s.watch(watch, j.lease, d, waiting)
	}()
	defer func() {
		stopWatch()
		<-watched
	}()
	if !s.take(j, d) {
		return
	}
	defer func() { <-s.slots }()
	waiting.Store(false)
	res, err := s.flow(j).Run(s.ctx, j.lease, d.cancel)
	s.settle(j.source, res, err)
	if res.End.Stage != "" {
		s.finishVia(j.lease.No)
	}
	if s.cfg.Ended != nil {
		s.cfg.Ended(s.ctx, j.lease.No, j.kg, res)
	}
	s.report(j.lease.No, res, err)
}

// forget lets go of what the run read by, once it is not driven any more. A run that came to its review may be confirmed, and driven again, before the goroutine
// that brought it there is over: what that goroutine takes out is its own entry only, so that the run stays one the service drives (a cancel is told to its
// runner, and it is not taken over again).
func (s *Service) forget(j *job, d *driven) {
	s.mu.Lock()
	if s.driven[j.lease.No] == d {
		delete(s.driven, j.lease.No)
	}
	s.mu.Unlock()
	if err := j.setup.Close(); err != nil {
		s.cfg.Log.Warn("praxium did not close what a run read by", slog.Int64("run", j.lease.No), slog.String("error", err.Error()))
	}
}

// take waits for a place among MaxRunning. A run that is canceled while it waits and has not computed anything ends as canceled without
// a place (as the runner would end it); any other is left to the runner, which takes the cancel where it may. A server that goes down
// leaves the waiting run where it is.
func (s *Service) take(j *job, d *driven) bool {
	select {
	case s.slots <- struct{}{}:
		return true
	default:
	}
	s.cfg.Log.Info("praxium holds a run until fewer runs are driven", slog.Int64("run", j.lease.No), slog.Int("max_running", MaxRunning))
	canceled := d.cancel
	for {
		select {
		case s.slots <- struct{}{}:
			return true
		case <-s.ctx.Done():
			s.report(j.lease.No, ingest.FlowResult{Left: ingest.LeftShutdown}, nil)
			return false
		case <-canceled:
			if done := s.cancelWaiting(j); done {
				return false
			}
			canceled = nil // the runner takes the cancel once the run has a place
		}
	}
}

// cancelWaiting ends a run that waits for a place and was canceled, when it is receiving or computing; done says it ended (or another
// server holds it now).
func (s *Service) cancelWaiting(j *job) bool {
	st, err := s.cfg.Store.RunState(s.ctx, j.lease.No)
	if err != nil || (st.Stage != ingest.RunReceiving && st.Stage != ingest.RunComputing) {
		return false
	}
	end := ingest.RunEnd{Stage: ingest.RunCanceled, Code: string(ingest.CodeRunCanceled)}
	err = s.cfg.Store.EndRunEmptied(s.ctx, j.lease, end)
	switch kernel.CodeOf(err) {
	case "":
		s.report(j.lease.No, ingest.FlowResult{End: end}, nil)
		return true
	case ingest.CodeRunLeaseLost, ingest.CodeRunHeld:
		s.report(j.lease.No, ingest.FlowResult{Left: ingest.LeftLeaseLost}, nil)
		return true
	}
	return false
}

// watch reads, at once and then every Poll, whether a cancel was asked for the run, and tells the runner; while the run waits for a place
// it renews its lease too.
func (s *Service) watch(ctx context.Context, l ingest.RunLease, d *driven, waiting *atomic.Bool) {
	t := time.NewTicker(s.cfg.Poll)
	defer t.Stop()
	for {
		if asked, err := s.cfg.Store.CancelAsked(ctx, l.No); err == nil && asked {
			d.close()
		}
		if waiting.Load() {
			if err := s.cfg.Store.RenewRun(ctx, l); err != nil && ctx.Err() == nil {
				s.cfg.Log.Warn("praxium could not renew the lease of a waiting run", slog.Int64("run", l.No), slog.String("error", err.Error()))
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// flow is the runner of the job.
func (s *Service) flow(j *job) *ingest.Flow {
	var guard ingest.Guard
	pin := s.pin()
	switch {
	case j.decision:
		pin = nil // it reads no source
	case s.cfg.Guards != nil:
		guard = s.cfg.Guards(j.accept)
	}
	return &ingest.Flow{Store: s.cfg.Store, Graph: s.cfg.KGs, KG: j.app, Keys: j.keys, Plans: j.plans, Reader: j.reader, Pages: s.cfg.Pages,
		Sizes: s.cfg.Sizes, Clock: s.cfg.Clock, Guard: guard, Wait: s.cfg.Wait, ReviewOnStop: j.unwatched, Pin: pin, Spool: s.cfg.Spool,
		Note: s.noterOf(j), Set: j.set.No}
}

// report says how a run came out.
func (s *Service) report(no int64, res ingest.FlowResult, err error) {
	attrs := []any{slog.Int64("run", no)}
	switch {
	case res.End.Stage != "":
		attrs = append(attrs, slog.String("end", string(res.End.Stage)), slog.String("code", res.End.Code))
		if res.Cause != "" {
			attrs = append(attrs, slog.String("cause", res.Cause))
		}
	case res.Left != "":
		attrs = append(attrs, slog.String("left", res.Left))
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", ingest.CauseText(err)))
	}
	s.cfg.Log.Info("praxium is done with a run for now", attrs...)
	if u := res.Upgrade; u != nil {
		// the merges are in the identity history of the KG with the cause upgrade (ADR-0266 decision 6): a person checks them and decides different where they are not one
		s.cfg.Log.Info("praxium computed a KG anew after the upgrade", slog.Int64("run", no), slog.Int("objects_merged", u.Merged), slog.Int("objects_split", u.Split), slog.Int("children_merged", u.Children))
	}
	s.signals.kick() // what refused the run of a signal may be gone with this run (it was open, or it was waiting for its review)
	s.tellLines(no, res)
	s.tell(no, res)
	if s.cfg.Done != nil {
		s.cfg.Done(no, res, err)
	}
}

// jobFor makes the part of a job that a start and a take-over share: the definition set of the run, the bundle of the plans of the
// sources of the KG and the writer of the KG, by the model of the definitions. The writer of a run that holds a set asks the lease of
// the KG with the effective hash of the set and brings the KG to it when the lease is refused for the definitions (ADR-0156).
func (s *Service) jobFor(ctx context.Context, setup Setup, kg graph.KGID, source string, reader ingest.PageReader) (*job, error) {
	j := &job{setup: setup, kg: kg, reader: reader}
	j.held, j.set = s.setOf(setup)
	var err error
	if j.plans, err = s.bundle(ctx, kg, source, plansFor(setup, source)); err != nil {
		return nil, err
	}
	if x, ok := setup.(ExceptionSetup); ok {
		j.plans.WithExceptions(x.Exceptions())
	}
	var kgs graph.Store = s.cfg.KGs
	opts := graph.Options{Semantic: Semantic, Sealed: s.cfg.Sealed}
	if j.held != nil {
		kgs, opts.DefinitionSet = &bringingKGs{KGs: s.cfg.KGs, j: j}, j.set.Hash
	}
	if j.keys, err = s.keysOf(ctx, kg); err != nil {
		return nil, err
	}
	j.app, err = graph.NewApplier(kgs, setup.Registry(), j.keys, s.cfg.Clock, s.cfg.IDs, opts)
	return j, err
}

// keysOf is the key provider a run of the KG hashes with: the one the KG has (KeysFor), read now, or the one of the service.
func (s *Service) keysOf(ctx context.Context, kg graph.KGID) (graph.KeyProvider, error) {
	if s.cfg.KeysFor == nil {
		return s.cfg.Keys, nil
	}
	keys, err := s.cfg.KeysFor(ctx, kg)
	if err == nil && keys == nil {
		err = kernel.Errorf(kernel.CodeInternal, "the key provider of KG %s was not given", kg)
	}
	return keys, err
}

// pin is what holds a run to the definition of its source: the sources of the service when they can say what it is now (ingest.SourcePin), and none
// otherwise (REQ-481).
func (s *Service) pin() ingest.SourcePin {
	if p, ok := s.cfg.Sources.(ingest.SourcePin); ok {
		return p
	}
	return nil
}

// tell says to Config.Changed that a run came to a state someone waits for. A run that is left for another reason (the server goes down,
// another server holds it) tells nothing: the next server tells its end.
func (s *Service) tell(no int64, res ingest.FlowResult) {
	if s.ctx.Err() != nil {
		return
	}
	switch {
	case res.End.Stage == ingest.RunSucceeded, res.End.Stage == ingest.RunFailed, res.End.Stage == ingest.RunCanceled:
	case res.End.Stage == "" && res.Left == ingest.LeftAwaiting:
	default:
		return
	}
	rec, err := s.cfg.Store.ReadRun(s.ctx, no)
	if err != nil {
		s.cfg.Log.Warn("praxium could not read a run to tell of it", slog.Int64("run", no), slog.String("error", err.Error()))
		return
	}
	change := RunChange{Run: no, KG: rec.KG, Source: rec.Source, End: res.End, Left: res.Left, Applied: res.Applied, Report: res.Report,
		Started: rec.StartedAt, Ended: rec.EndedAt, Set: rec.SetNo, Guard: res.Guard, Times: res.Times}
	if rec.Trigger == ingest.TriggerStream && s.streamTold(no, rec, res, &change) {
		return
	}
	if s.cfg.Changed != nil {
		s.cfg.Changed(change)
	}
}

// tellLines tells the log, for each dataset of a run that has lines it could not read, how many there were and the first of them with why
// (ADR-0238): the words are the ones of the report, taken out of the secrets and cut.
func (s *Service) tellLines(no int64, res ingest.FlowResult) {
	for _, d := range res.Report.Datasets {
		if d.Unreadable == 0 || d.Samples == nil || len(d.Samples.Items) == 0 {
			continue
		}
		first := d.Samples.Items[0]
		s.cfg.Log.Warn("praxium could not read lines of a dataset", slog.Int64("run", no), slog.String("dataset", d.Dataset), slog.Int("unreadable", d.Unreadable),
			slog.Int("sampled", len(d.Samples.Items)), slog.Int("first_line", first.Line), slog.String("first_column", first.Column), slog.String("first_reason", first.Text))
	}
}
