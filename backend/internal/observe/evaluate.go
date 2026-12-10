package observe

import (
	"sort"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/lineage"
)

// The built-in checks (data-observability.md 5.2). The names are closed; a check of an objective is named objective: and the id of the objective.
const (
	CheckRunFailed         = "run_failed"
	CheckGuardBlocked      = "guard_blocked"
	CheckApplyHeld         = "apply_held"
	CheckStale             = "stale"
	CheckNoData            = "no_data"
	CheckUnbalanced        = "unbalanced"
	CheckCaptureIncomplete = "capture_incomplete"
	CheckExpectation       = "expectation_violated"
	CheckPaused            = "paused"
	// CheckWaitingPrefix is the check of a source whose rows have waited too long for another source that is not collected (ADR-0218); it is named
	// waiting_too_long: and the id of the source waited for.
	CheckWaitingPrefix   = "waiting_too_long:"
	CheckObjectivePrefix = "objective:"
)

// WaitFactor is how many periods of a source that is waited for the rows that wait for it may go without it being collected before the wait is too long: the
// same number as for a source that is not read (StaleFactor), since a source that is waited for is late the same way (assumption, defaults.md).
const WaitFactor = StaleFactor

// WaitDefaultLimit is the time after which a wait is too long when neither the source that waits nor the one waited for has a schedule to measure it by (assumption,
// defaults.md).
const WaitDefaultLimit = 7 * 24 * time.Hour

// StaleFactor is how many periods of its schedule a source may go without a whole read before it is stale (assumption, defaults.md).
const StaleFactor = 2.0

// SourceInfo is what the definitions say of a source that the health needs: how often the server runs it (zero when it has no schedule) and whether it was
// stopped on purpose (disabled in its definition, put on hold by an operator).
type SourceInfo struct {
	ID     string
	Every  time.Duration
	Paused bool
	// Consumer is the checks of the consumer of a source of the kafka adapter, which has no run to judge it by (ADR-0231): what is wrong with it now, each with
	// the state it makes. Empty for a consumer that is well and for the other sources.
	Consumer []Check
}

// EvalInput is what an evaluation is made of.
type EvalInput struct {
	KG         string
	Now        time.Time
	Set        int64
	Graph      *lineage.Graph
	Sources    []SourceInfo
	Objectives []Objective
	Facts      *Facts
	// History is the judgements of the objectives in their periods, before this evaluation.
	History []Judgement
}

// EvalResult is what an evaluation gives: the health of every resource, the freshness signals of the sources, the judgements of the objectives and where each
// objective stands with them.
type EvalResult struct {
	Rows        []Health
	Signals     []Signal
	Judgements  []Judgement
	Statuses    []Status
	Transitions []Transition
}

// healthKind maps a node of the lineage to the kind of resource of the health, or "" for a node that has none (columns, refinements, identifiers).
func healthKind(n lineage.Node) (kind, id string) {
	switch n.Kind {
	case lineage.NodeSource:
		return ResSource, n.Name
	case lineage.NodeDataset:
		return ResDataset, strings.TrimPrefix(n.ID, "dataset:")
	case lineage.NodeFeed:
		return ResFeed, n.Name
	case lineage.NodeObjectType:
		return ResObjectType, n.Name
	case lineage.NodeAttribute:
		return ResAttribute, n.Name
	case lineage.NodeLinkType:
		return ResLinkType, n.Name
	}
	return "", ""
}

// NodeID is the id of the node of the lineage a resource is.
func NodeID(kind, id string) string {
	switch kind {
	case ResSource:
		return "source:" + id
	case ResDataset:
		return "dataset:" + id
	case ResFeed:
		return "feed:" + id
	case ResObjectType:
		return "type:" + id
	case ResAttribute:
		return "attribute:" + id
	case ResLinkType:
		return "link_type:" + id
	}
	return ""
}

type own struct {
	state  string
	checks []Check
}

func (o *own) add(name, state string, observed, threshold float64) {
	o.checks = append(o.checks, Check{Name: name, State: state, Observed: observed, Threshold: threshold})
}

// settle gives the state the checks make: failing over degraded over healthy.
func (o *own) settle(base string) {
	o.state = base
	for _, c := range o.checks {
		if c.State == Failing {
			o.state = Failing
			return
		}
		if c.State == Degraded {
			o.state = Degraded
		}
	}
}

// Evaluate judges the objectives and then the health of every resource of the lineage (data-observability.md 5.3, 5.4). It reads nothing and keeps
// nothing: the store is the caller's.
func Evaluate(in EvalInput) EvalResult {
	if in.Graph == nil {
		return EvalResult{}
	}
	ev := &evaluation{in: in, facts: in.Facts, nodes: in.Graph.Nodes(), owns: map[string]*own{}, signalled: map[string]bool{}}
	if ev.facts == nil {
		ev.facts = &Facts{Runs: map[string]*SourceRuns{}, Datasets: map[string]*DatasetFacts{}, Fill: map[string]Signal{}}
	}
	ev.res.Judgements, ev.res.Statuses = judgeObjectives(in, ev.facts)
	ev.ownChecks()
	ev.objectiveChecks()
	ev.settleAll()
	ev.rows()
	SortHealth(ev.res.Rows)
	sort.SliceStable(ev.res.Signals, func(i, j int) bool { return ev.res.Signals[i].ID < ev.res.Signals[j].ID })
	return ev.res
}

// evaluation is the state of one Evaluate: what each node is on its own, which have a signal, and the result being made.
type evaluation struct {
	in        EvalInput
	facts     *Facts
	nodes     []lineage.Node
	owns      map[string]*own
	signalled map[string]bool
	res       EvalResult
}

// ownChecks sets what each source and dataset is on its own, from the runs and what the runs said.
func (ev *evaluation) ownChecks() {
	infos := map[string]SourceInfo{}
	for _, s := range ev.in.Sources {
		infos[s.ID] = s
	}
	for _, n := range ev.nodes {
		kind, id := healthKind(n)
		if kind == "" {
			continue
		}
		o := &own{state: Unknown}
		ev.owns[n.ID] = o
		switch kind {
		case ResSource:
			ev.signalled[n.ID] = ownSource(o, infos[id], ev.facts.Runs[id], ev.in.Now, &ev.res, ev.in)
			if !infos[id].Paused {
				waitChecks(o, infos[id], infos, ev.facts.Waiting[id], ev.in, &ev.res)
			}
		case ResDataset:
			ev.signalled[n.ID] = ownDataset(o, ev.facts.Datasets[id])
		}
	}
}

// objectiveChecks adds the check of an objective that is missed to the resource it is about; an objective that is met is a signal of that resource.
func (ev *evaluation) objectiveChecks() {
	statusOf := map[string]Status{}
	for _, st := range ev.res.Statuses {
		statusOf[st.Objective.ID] = st
	}
	for _, ob := range ev.in.Objectives {
		st, ok := statusOf[ob.ID]
		if !ok {
			continue
		}
		id := NodeID(ob.Target.Kind, ob.Target.ID)
		o := ev.owns[id]
		if o == nil {
			continue
		}
		switch st.State {
		case Degraded:
			o.add(CheckObjectivePrefix+ob.ID, Degraded, st.MissRatio, ob.MissAllowed)
			ev.signalled[id] = true
		case Healthy:
			ev.signalled[id] = true
		}
	}
}

// settleAll gives each node its own state: what its checks make, else healthy when something it is made of has run, else unknown.
func (ev *evaluation) settleAll() {
	for _, n := range ev.nodes {
		o := ev.owns[n.ID]
		if o == nil || o.state == Paused {
			continue
		}
		switch {
		case len(o.checks) > 0:
			o.settle(Healthy)
		case ev.signalled[n.ID] || sourceAbove(ev.in.Graph, n.ID, ev.signalled):
			o.state = Healthy
		default:
			o.state = Unknown
		}
	}
}

// rows makes the row of each node: its own state, or affected upstream when something above it is bad, with the root causes.
func (ev *evaluation) rows() {
	g := ev.in.Graph
	badAbove := map[string][]string{}
	for _, n := range ev.nodes {
		if o := ev.owns[n.ID]; o != nil && Bad(o.state) {
			for _, d := range g.Reach(n.ID, lineage.Down) {
				badAbove[d] = append(badAbove[d], n.ID)
			}
		}
	}
	for _, n := range ev.nodes {
		kind, id := healthKind(n)
		o := ev.owns[n.ID]
		if kind == "" || o == nil {
			continue
		}
		h := Health{KG: ev.in.KG, Kind: kind, ID: id, Own: o.state, State: o.state, Checks: append([]Check{}, o.checks...), Causes: []CauseRef{}, Set: ev.in.Set}
		if h.State != Paused && !Bad(h.State) && len(badAbove[n.ID]) > 0 {
			h.State = AffectedUpstream
		}
		h.Causes = causesOf(n.ID, ev.owns, badAbove, g)
		ev.res.Rows = append(ev.res.Rows, h)
	}
}

// causesOf is the root causes of a node: itself when it is bad and nothing above it is, else the bad nodes above it that nothing bad is above.
func causesOf(id string, owns map[string]*own, badAbove map[string][]string, g *lineage.Graph) []CauseRef {
	var roots []string
	if o := owns[id]; o != nil && Bad(o.state) && len(badAbove[id]) == 0 {
		roots = []string{id}
	}
	for _, b := range badAbove[id] {
		if len(badAbove[b]) == 0 {
			roots = append(roots, b)
		}
	}
	out := []CauseRef{}
	sort.Strings(roots)
	for _, r := range roots {
		n, _ := g.Node(r)
		kind, rid := healthKind(n)
		o := owns[r]
		ref := CauseRef{Kind: kind, ID: rid, State: o.state}
		for _, c := range o.checks {
			if c.State == o.state {
				ref.Check = c.Name
				break
			}
		}
		out = append(out, ref)
	}
	return out
}

// ownSource sets the checks of a source and says whether it has a signal.
func ownSource(o *own, info SourceInfo, runs *SourceRuns, now time.Time, res *EvalResult, in EvalInput) bool {
	if info.Paused {
		o.state = Paused
		o.add(CheckPaused, Paused, 1, 0)
		return runs != nil && runs.Last != nil
	}
	o.checks = append(o.checks, info.Consumer...)
	if runs == nil || runs.Last == nil {
		return len(info.Consumer) > 0
	}
	lastRunChecks(o, runs.Last)
	if info.Every > 0 && runs.Good != nil {
		age := now.Sub(runs.Good.At)
		if age < 0 {
			age = 0
		}
		s := Signal{KG: in.KG, Kind: ResSource, ID: info.ID, Metric: MFreshnessAge, Window: WindowEval, At: now, Run: runs.Good.Run, Set: in.Set}
		res.Signals = append(res.Signals, ratio(s, int64(age.Seconds()), int64(info.Every.Seconds())))
		if ratioAge := float64(age) / float64(info.Every); ratioAge > StaleFactor {
			o.add(CheckStale, Degraded, ratioAge, StaleFactor)
		}
	}
	return true
}

// waitLimit is how long rows may wait for a source before the wait is too long: WaitFactor periods of the source waited for, or of the one that waits when
// the first has no schedule, or WaitDefaultLimit when neither has one.
func waitLimit(waiting, waited SourceInfo) time.Duration {
	every := waited.Every
	if every <= 0 {
		every = waiting.Every
	}
	if every <= 0 {
		return WaitDefaultLimit
	}
	return time.Duration(WaitFactor * float64(every))
}

// waitChecks gives the signal of each wait of a source and adds the check of the ones that are too long: rows of the source have waited for a source that is
// not collected (not yet ingested, disabled or on hold) for longer than its period says it should take. The rows are no problems, so only this tells that the
// wait does not end (ADR-0218).
func waitChecks(o *own, info SourceInfo, infos map[string]SourceInfo, waits []WaitFact, in EvalInput, res *EvalResult) {
	for _, w := range waits {
		detail := WaitDetail(w.Reason, w.Source)
		limit := waitLimit(info, infos[w.Source])
		if !SafeText(detail) || limit <= 0 || w.Since.IsZero() {
			continue
		}
		age := in.Now.Sub(w.Since)
		if age < 0 {
			age = 0
		}
		s := Signal{KG: in.KG, Kind: ResSource, ID: info.ID, Detail: detail, Metric: MWaitingAge, Window: WindowEval, At: in.Now, Set: in.Set}
		s = ratio(s, int64(age.Seconds()), int64(limit.Seconds()))
		res.Signals = append(res.Signals, s)
		if age > limit && SafeText(CheckWaitingPrefix+w.Source) {
			o.add(CheckWaitingPrefix+w.Source, Degraded, s.Value, 1)
		}
	}
}

// lastRunChecks adds the check of how the newest run of a source ended.
func lastRunChecks(o *own, last *RunInfo) {
	switch last.Result {
	case ResultFailed:
		o.add(CheckRunFailed, Failing, 1, 0)
	case ResultCanceled:
		o.add(CheckGuardBlocked, Failing, 1, 0)
	case ResultAwaiting:
		if last.Stops() {
			o.add(CheckGuardBlocked, Failing, 1, 0)
		} else {
			o.add(CheckApplyHeld, Degraded, 1, 0)
		}
	}
}

// ownDataset sets the checks of a dataset from what the newest whole run said of it, and says whether it has a signal.
func ownDataset(o *own, d *DatasetFacts) bool {
	if d == nil {
		return false
	}
	switch {
	case d.Complete && d.Records == 0:
		o.add(CheckNoData, Degraded, 0, 1)
	case !d.Complete:
		o.add(CheckCaptureIncomplete, Degraded, 0, 1)
	}
	if d.HasBalance && !d.Balanced {
		o.add(CheckUnbalanced, Degraded, 0, 1)
	}
	if d.Violations > 0 {
		o.add(CheckExpectation, Degraded, float64(d.Violations), 0)
	}
	return true
}

// sourceAbove says whether a source that has a signal is above the node: what it is made of has run.
func sourceAbove(g *lineage.Graph, id string, signalled map[string]bool) bool {
	for _, up := range g.Reach(id, lineage.Up) {
		if n, _ := g.Node(up); n.Kind == lineage.NodeSource && signalled[up] {
			return true
		}
	}
	return false
}
