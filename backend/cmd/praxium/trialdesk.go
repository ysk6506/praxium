package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/events"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The service of the trial ingests (ADR-0245, httpapi.TrialIngests). A trial runs the flow of a run of the source with the definition a person is writing, through
// the reader a run reads with (the same adapters, the same egress policy, the same opening of the secrets), in a schema of its own that no run and no KG
// shares (it reads the tables of the KG through views that refuse a write), to where a run waits for its review: what it shows is the report of that run
// and the reasons of the safeguards. It writes nothing to a KG, to the raw records or to the state of a source. The schema is dropped when the trial ends,
// whichever way it ends; a schema that is left is dropped by the sweep.

// trialKeep is how long a trial is kept after it started (expires_at).
const trialKeep = 24 * time.Hour

// trialSweepEvery is how often the schemas and the rows of trials that are over are let go of.
const trialSweepEvery = time.Minute

// trialWatchEvery is how often a running trial looks for a cancel that was asked, on this server or another, and for a run of its source that started.
const trialWatchEvery = time.Second

// The codes a trial ends with besides those of a source that could not be read (ingest.ClassifyRunError): the ends ADR-0241 names, and the one of a server that
// stopped while the trial ran.
const (
	endTrialPreempted = "ingest_trial_preempted"
	endTrialLimit     = "ingest_trial_limit"
	endTrialCanceled  = "ingest_trial_canceled"
	endTrialStopped   = "ingest_trial_server_stopped"
)

// trialStore is what the service keeps its record and its schemas in (pgingest.Store).
type trialStore interface {
	OpenTrial(ctx context.Context, o pgingest.TrialOpen) (pgingest.TrialRow, error)
	BuildTrialSpace(ctx context.Context, no int64, kg graph.KGID, source string, datasets []string, types []int) (pgingest.SourceRef, error)
	ForTrial(no int64) *pgingest.Store
	MoveTrial(ctx context.Context, no int64, stage string, used json.RawMessage) error
	EndTrial(ctx context.Context, no int64, stage string, used, result json.RawMessage, now time.Time) (bool, error)
	AskTrialCancel(ctx context.Context, no int64) (bool, error)
	ReadTrial(ctx context.Context, no int64) (pgingest.TrialRow, error)
	ListTrials(ctx context.Context, f pgingest.TrialFilter) ([]pgingest.TrialRow, error)
	SweepTrials(ctx context.Context, now time.Time, owner string, lost json.RawMessage) (int, error)
	ListRuns(ctx context.Context, f ingest.RunFilter) ([]ingest.RunRecord, error)
}

// trialHolder gives the service of the trials what the server has once the service of the runs is made, and the service back to whoever closes it. It is the
// way the assembly of the sources (which makes the store of the runs) and the assembly of the routes (which makes the desk of the items) meet.
type trialHolder struct {
	mu     sync.Mutex
	store  trialStore
	owner  string
	limits httpapi.TrialLimits
	base   context.Context
	keys   trialKeys
	desk   *trialDesk
}

// trialKeys gives the key provider a trial hashes with (hashKeys.ForTrial).
type trialKeys func(ctx context.Context, kg graph.KGID) (graph.KeyProvider, error)

func (h *trialHolder) set(base context.Context, store trialStore, owner string, limits httpapi.TrialLimits, keys trialKeys) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.base, h.store, h.owner, h.limits, h.keys = base, store, owner, limits, keys
}

// trialReady is what the holder gives once the service of the runs was made.
type trialReady struct {
	base   context.Context
	store  trialStore
	owner  string
	limits httpapi.TrialLimits
	keys   trialKeys
}

// ready gives the parts when the service of the runs was made.
func (h *trialHolder) ready() (trialReady, bool) {
	if h == nil {
		return trialReady{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return trialReady{base: h.base, store: h.store, owner: h.owner, limits: h.limits, keys: h.keys}, h.store != nil
}

func (h *trialHolder) attach(d *trialDesk) {
	h.mu.Lock()
	h.desk = d
	h.mu.Unlock()
}

// close stops the trials that run and waits for them to end, so that they drop their schemas before the pools close.
func (h *trialHolder) close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	d := h.desk
	h.mu.Unlock()
	if d != nil {
		d.close()
	}
}

type trialDesk struct {
	store  trialStore
	items  *itemsDesk
	ops    *sourceOps
	kgs    graph.Store
	events *events.Log
	clock  kernel.Clock
	log    *slog.Logger
	owner  string
	limits httpapi.TrialLimits
	base   context.Context
	keys   trialKeys
	// hold says whether an operator put a source on hold, for the reason a source that is not collected is shown with.
	hold func(string) bool
	// dups is the scan for duplicates, which judges what a trial would make against the KG; nil when the server has none.
	dups *dupDesk
	// tmpDir is where the spools of the derived datasets of a trial are made, as for a run (checkSpoolDir looked at it when the server started).
	tmpDir string

	mu   sync.Mutex
	live map[int64]context.CancelCauseFunc
	wg   sync.WaitGroup
}

var _ httpapi.TrialIngests = (*trialDesk)(nil)

// trialParts is what the desk is made of besides the holder.
type trialParts struct {
	items  *itemsDesk
	ops    *sourceOps
	kgs    graph.Store
	events *events.Log
	clock  kernel.Clock
	log    *slog.Logger
	hold   func(string) bool
	dups   *dupDesk
	// tmpDir is the temporary directory of the server, where the spools of derived datasets are made (empty is the one of the system).
	tmpDir string
}

// newTrialDesk makes the service, lets go of what trials of this server left when it stopped, and starts the sweep that lets go of the rest.
func newTrialDesk(h *trialHolder, p trialParts) *trialDesk {
	r, ok := h.ready()
	if !ok {
		return nil
	}
	store := r.store
	d := &trialDesk{store: store, items: p.items, ops: p.ops, kgs: p.kgs, events: p.events, clock: p.clock, log: p.log, owner: r.owner, limits: r.limits, base: r.base, keys: r.keys, hold: p.hold, dups: p.dups, tmpDir: p.tmpDir,
		live: map[int64]context.CancelCauseFunc{}}
	lost := d.resultOf(trialOutcome{end: trialEnd{Class: string(ingest.EndTransient), Code: endTrialStopped, Reason: "the server stopped while the trial ran"}})
	if _, err := store.SweepTrials(r.base, p.clock.Now(), r.owner, lost); err != nil {
		d.log.Warn("praxium could not let go of the trials a stop left", slog.String("error", err.Error()))
	}
	d.wg.Add(1)
	go d.sweep()
	h.attach(d)
	return d
}

// sweep lets go of the schemas and the rows that no trial needs, every minute until the server stops.
func (d *trialDesk) sweep() {
	defer d.wg.Done()
	t := time.NewTicker(trialSweepEvery)
	defer t.Stop()
	for {
		select {
		case <-d.base.Done():
			return
		case <-t.C:
			if _, err := d.store.SweepTrials(d.base, d.clock.Now(), "", nil); err != nil && d.base.Err() == nil {
				d.log.Warn("praxium could not let go of the schemas of trials", slog.String("error", err.Error()))
			}
		}
	}
}

// close stops every trial this server runs and waits for them: each ends as failed with the code of a server that stopped, and drops its schema.
func (d *trialDesk) close() {
	d.mu.Lock()
	for _, stop := range d.live {
		stop(errTrialStopped)
	}
	d.mu.Unlock()
	d.wg.Wait()
}

var (
	errTrialCanceled  = errors.New("a person canceled the trial")
	errTrialPreempted = errors.New("a run of the source started")
	errTrialStopped   = errors.New("the server stopped")
)

// Limits implements httpapi.TrialIngests.
func (d *trialDesk) Limits() httpapi.TrialLimits { return d.limits }

// trialLimit is what one trial is held to, as it is kept with the trial.
type trialLimit struct {
	MaxRequests int `json:"max_requests"`
	MaxRecords  int `json:"max_records"`
	MaxSeconds  int `json:"max_seconds"`
}

// effective is what the request asks for held to the caps: nothing named is the default.
func (d *trialDesk) effective(ask httpapi.TrialAsk) trialLimit {
	pick := func(asked, def, capping int) int {
		if asked <= 0 {
			return min(def, capping)
		}
		return min(asked, capping)
	}
	l := d.limits
	return trialLimit{MaxRequests: pick(ask.MaxRequests, l.MaxRequests, l.MaxRequestsCap), MaxRecords: pick(ask.MaxRecords, l.MaxRecords, l.MaxRecordsCap),
		MaxSeconds: pick(ask.MaxSeconds, l.MaxSeconds, l.MaxSecondsCap)}
}

// trialCandidate is the candidate as it is kept: what it is (a hash of the items), how far it goes (the class of its change) and what each item is.
type trialCandidate struct {
	ContentHash string          `json:"content_hash"`
	ChangeClass string          `json:"change_class"`
	Items       []trialItemView `json:"items"`
}

type trialItemView struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Change string `json:"change"`
}

// Start implements httpapi.TrialIngests: the candidate is laid over the head and compiled, the caller is judged by what it changes, the source is looked at for a
// run that is not over, and the trial is recorded with its schema and goes on in the background.
func (d *trialDesk) Start(ctx context.Context, in httpapi.TrialStartInput, who httpapi.ItemsWho) (httpapi.TrialIngest, error) {
	plan, plans, cand, err := d.candidate(ctx, in, who)
	if err != nil {
		return httpapi.TrialIngest{}, err
	}
	if cand.ChangeClass != "connection" && !in.CanInspect && !who.AllowConnection {
		return httpapi.TrialIngest{}, &httpapi.ItemsNeedConnection{Item: -1, Reasons: []string{"inspect_sources"}}
	}
	kg, err := d.kgs.GetKG(ctx, in.KG)
	if err != nil {
		return httpapi.TrialIngest{}, err
	}
	if no, open, err := d.runOpen(ctx, kg.ID, in.SourceID); err != nil {
		return httpapi.TrialIngest{}, err
	} else if open {
		return httpapi.TrialIngest{}, &httpapi.TrialRunOpen{RunNo: no}
	}
	limits := d.effective(in.Ask)
	candJSON, _ := json.Marshal(cand)
	limJSON, _ := json.Marshal(limits)
	row, err := d.store.OpenTrial(ctx, pgingest.TrialOpen{KG: kg.ID.String(), Source: in.SourceID, CreatedBy: in.Actor, Owner: d.owner, Read: in.Read,
		Candidate: candJSON, Limits: limJSON, Now: d.clock.Now(), Keep: trialKeep, MaxConcurrent: d.limits.MaxConcurrent})
	if err != nil {
		return httpapi.TrialIngest{}, d.openError(err)
	}
	runCtx, stop := context.WithCancelCause(d.base)
	d.mu.Lock()
	d.live[row.No] = stop
	d.mu.Unlock()
	d.wg.Add(1)
	go d.run(runCtx, stop, trialJob{row: row, plan: plan, plans: plans, limits: limits, kg: kg.ID})
	return d.view(row), nil
}

// openError turns a refusal of the record into what the routes answer.
func (d *trialDesk) openError(err error) error {
	var busy *pgingest.TrialBusy
	var off *pgingest.TrialWorkspaceError
	switch {
	case errors.As(err, &busy):
		return &httpapi.TrialBusy{What: busy.What, Limit: busy.Limit}
	case errors.As(err, &off):
		d.log.Warn("praxium cannot make the schema of a trial", slog.String("sqlstate", off.State))
		return &httpapi.TrialWorkspaceOff{}
	}
	return err
}

// runOpen says whether the source has a run that is not over, and which.
func (d *trialDesk) runOpen(ctx context.Context, kg graph.KGID, source string) (int64, bool, error) {
	open := []ingest.RunStage{}
	for _, st := range ingest.RunStages() {
		if !st.Over() {
			open = append(open, st)
		}
	}
	runs, err := d.store.ListRuns(ctx, ingest.RunFilter{KG: kg, Source: source, Stages: open, Limit: 1})
	if err != nil || len(runs) == 0 {
		return 0, false, err
	}
	return runs[0].No, true, nil
}

// candidate lays the items over the head of the definitions and compiles the set they make, as a preview does. It gives the plan of the source the trial is of
// and what the candidate is. The caller that changes a connection must hold run_sources (the refusal says so).
func (d *trialDesk) candidate(ctx context.Context, in httpapi.TrialStartInput, who httpapi.ItemsWho) (*ingest.Plan, []*ingest.Plan, trialCandidate, error) {
	st, _, err := d.items.head(ctx)
	if err != nil {
		return nil, nil, trialCandidate{}, err
	}
	p, err := d.items.plan(ctx, st, httpapi.ItemsInput{Items: in.Items}, false)
	if err != nil {
		return nil, nil, trialCandidate{}, err
	}
	if p.missing != nil {
		return nil, nil, trialCandidate{}, p.missing
	}
	if len(p.shape) > 0 || len(p.compile) > 0 {
		return nil, nil, trialCandidate{}, &httpapi.ItemsInvalid{Problems: p.problems(), Omitted: p.omitted}
	}
	if err := p.refusal(who); err != nil {
		return nil, nil, trialCandidate{}, err
	}
	for _, pl := range p.plans {
		if pl.Source.ID == in.SourceID {
			return pl, p.plans, trialCandidateOf(in.Items, p), nil
		}
	}
	return nil, nil, trialCandidate{}, &httpapi.ItemsInvalid{Problems: []httpapi.ItemProblem{{Item: -1, Pointer: "/source_id", Code: "not_found.resource",
		Params: map[string]any{"resource": "source", "id": in.SourceID}, Message: "the candidate has no source " + in.SourceID + " with a mapping to read it by"}}}
}

// trialCandidateOf says what the candidate is: a hash of its items (kind, name and document, in the order of the kind and the name) and the class of the change.
func trialCandidateOf(items []httpapi.ItemInput, p *itemPlan) trialCandidate {
	c := trialCandidate{ChangeClass: "none", Items: []trialItemView{}}
	for _, v := range p.verdicts {
		c.Items = append(c.Items, trialItemView{Kind: v.Kind, Name: v.Name, Status: v.Status, Change: v.Change})
		switch {
		case v.Change == "connection":
			c.ChangeClass = "connection"
		case v.Change == "mapping" && c.ChangeClass != "connection":
			c.ChangeClass = "mapping"
		}
	}
	lines := make([]string, 0, len(items))
	for _, it := range items {
		lines = append(lines, fmt.Sprintf("%s/%s/%t/%s", it.Kind, it.Name, it.Remove, it.Body))
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	c.ContentHash = "sha256:" + hex.EncodeToString(sum[:])
	return c
}

// Get implements httpapi.TrialIngests.
func (d *trialDesk) Get(ctx context.Context, id int64) (httpapi.TrialIngest, error) {
	row, err := d.store.ReadTrial(ctx, id)
	if err != nil {
		return httpapi.TrialIngest{}, err
	}
	return d.view(row), nil
}

// List implements httpapi.TrialIngests.
func (d *trialDesk) List(ctx context.Context, f httpapi.TrialListFilter) ([]httpapi.TrialIngest, error) {
	rows, err := d.store.ListTrials(ctx, pgingest.TrialFilter{CreatedBy: f.CreatedBy, Source: f.Source, Stage: f.Stage, Before: f.Before, Limit: f.Limit})
	if err != nil {
		return nil, err
	}
	out := make([]httpapi.TrialIngest, 0, len(rows))
	for _, r := range rows {
		out = append(out, d.view(r))
	}
	return out, nil
}

// Cancel implements httpapi.TrialIngests: the ask is kept, so that the server that runs the trial sees it, and the trial is told at once when this one runs it.
func (d *trialDesk) Cancel(ctx context.Context, id int64) (httpapi.TrialIngest, error) {
	if _, err := d.store.AskTrialCancel(ctx, id); err != nil {
		return httpapi.TrialIngest{}, err
	}
	d.mu.Lock()
	stop := d.live[id]
	d.mu.Unlock()
	if stop != nil {
		stop(errTrialCanceled)
	}
	return d.Get(ctx, id)
}

// view is a trial as the routes read it: the record with the documents of its result opened.
func (d *trialDesk) view(r pgingest.TrialRow) httpapi.TrialIngest {
	t := httpapi.TrialIngest{ID: r.No, SourceID: r.Source, Stage: r.Stage, Read: r.Read, CreatedBy: r.CreatedBy, Candidate: r.Candidate, Limits: r.Limits, Used: r.Used,
		CancelAsked: r.CancelAsked, StartedAt: r.StartedAt, EndedAt: r.EndedAt, ExpiresAt: r.ExpiresAt}
	t.KG = r.KG
	if len(t.Used) <= 2 { // a trial that has used nothing yet keeps no document of it
		t.Used = mustJSON(trialUsed{})
	}
	var res trialResult
	if len(r.Result) > 0 && json.Unmarshal(r.Result, &res) == nil {
		t.Report, t.Guard, t.Reads, t.End, t.Times, t.Samples, t.Overlaps = res.Report, res.Guard, res.Reads, res.End, res.Times, res.Samples, res.Overlaps
	}
	return t
}
