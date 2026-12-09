package ingest

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The safeguards of the new ingestion flow (ADR-0130, REQ-118): before its apply, a run is judged by what its receiving saw of the datasets
// of its source, by the objects its difference closes against the objects of their types that are alive, and by what the marks of its source
// say (it never applied, or it applied another definition set). The safeguards find the reasons; a policy, which the caller chooses, says
// which of them stop the run. A run that is stopped ends as canceled with CodeGuardStop, and the reasons are kept in its counts. A reason
// holds codes and numbers only, never a value of the source.

// The codes of the reasons. A code is never renamed or reused: a person who lets a run go on names them (accept).
const (
	// GuardFirstApply: the source has never applied a definition set (its first apply).
	GuardFirstApply = "first_apply"
	// GuardDefinitionsChanged: the definition set of the run is not the one the source applied last.
	GuardDefinitionsChanged = "definitions_changed"
	// GuardRulesChanged: the rules of the computation of this program (ComputationRules) are not the ones the source applied last by, so
	// the run computes everything again, whether or not the definitions changed (ADR-0148 decision 12, ADR-0150).
	GuardRulesChanged = "computation_rules_changed"
	// GuardIncomplete: a dataset of the source was not read whole (left out whole, not given, or read as what was seen).
	GuardIncomplete = "incomplete"
	// GuardMassLoss: the run closes many of the objects of a type.
	GuardMassLoss = "mass_loss"
	// GuardStageLimit: the run would have staged more bytes than limits.max_stage_bytes of its source allows while it received the
	// datasets (Bytes is what it would have staged, Limit the limit). It is found while receiving and always stops the run, so it
	// is not one of GuardCodes: accepting it would let nothing go on. The way on is a higher limit, or a source that gives less.
	GuardStageLimit = "stage_limit"
)

// GuardCodes lists the codes of the reasons, sorted.
func GuardCodes() []string {
	return []string{GuardRulesChanged, GuardDefinitionsChanged, GuardFirstApply, GuardIncomplete, GuardMassLoss}
}

// CodeGuardStop is the code a run the safeguards stopped ends with (canceled).
const CodeGuardStop kernel.Code = "ingest_guard_stop"

// The rule of the mass loss (defaults.md): the objects a run closes of a type are a mass loss when they are at least MassLossPercent percent of
// the objects of the type that are alive and at least MassLossFloor, or when they are MassLossCount or more. A type is judged by its own
// objects, so that a small feed that goes whole is caught in a KG of many types.
const (
	MassLossPercent = 10
	MassLossFloor   = 5
	MassLossCount   = 500
)

// SourceMarks is what the marks of the source and of its KG said when the run began to receive (the record of the run keeps it, so every step
// and every server that takes the run over sees the same). FullReceive: the source is received whole. FullCompute: a source of the KG is
// marked so that the next run computes everything (a restore, a run discarded after its apply, a new source). First: the source never
// applied a definition set. SetChanged: it applied one that is not the run's. RulesChanged: it applied by other rules of the computation than
// this program's (ComputationRules); the hash of the definitions does not hold them, so that the two are told apart (ADR-0150).
type SourceMarks struct {
	FullReceive  bool
	FullCompute  bool
	First        bool
	SetChanged   bool
	RulesChanged bool
}

// Full says that the run computes everything: the KG is marked so, the definitions changed since the source applied last (a mapping that
// changed may change any object, not only the ones of the records the run reads), or the rules of the computation did (a value chosen by
// the former rules is not left beside the ones the new rules chose for the objects the run reads).
func (m SourceMarks) Full() bool { return m.FullCompute || m.SetChanged || m.RulesChanged }

// Recheck says that the run makes the problems of the definitions again for every record of its source (ADR-0146): the definitions changed
// since the source applied last, so the problems its records got by the former ones are not the definitions' any more. A run that only
// computes everything (a restore, a discard, a new source) has the definitions the problems were made by.
func (m SourceMarks) Recheck() bool { return m.SetChanged }

// GuardClosed is how many objects of a type the difference of a run closes.
type GuardClosed struct {
	TypeNo int
	Type   string
	Rows   int
}

// GuardInput is what the safeguards judge a run by: its KG, the datasets of its source, what the report says of the datasets received, the
// objects the difference closes by type, and the marks the run began with.
type GuardInput struct {
	KG       graph.KGID
	Datasets []string
	Received []ReportDataset
	Closed   []GuardClosed
	Marks    SourceMarks
}

// GuardReason is one reason, with its numbers: the type and the objects closed and alive (mass_loss; Live is not counted for a type that
// closes MassLossCount or more), or the datasets of the source, the ones left out and the ones read as what was seen (incomplete). Stop says
// that the policy stops the run for it.
type GuardReason struct {
	Code     string `json:"code"`
	Type     string `json:"type,omitempty"`
	Closed   int    `json:"closed,omitempty"`
	Live     int    `json:"live,omitempty"`
	Datasets int    `json:"datasets,omitempty"`
	LeftOut  int    `json:"left_out,omitempty"`
	SeenOnly int    `json:"seen_only,omitempty"`
	// Dataset, Expectation and Violations are the numbers of expectation_failed: the dataset, the kind of the expectation, how many records (or
	// records short, for min_records) violated it.
	Dataset string `json:"dataset,omitempty"`
	// Feed is the feed of the expectation when it was one of a feed.
	Feed        string `json:"feed,omitempty"`
	Expectation string `json:"expectation,omitempty"`
	Violations  int    `json:"violations,omitempty"`
	// Bytes and Limit are the numbers of stage_limit.
	Bytes int64 `json:"bytes,omitempty"`
	Limit int64 `json:"limit,omitempty"`
	Stop  bool  `json:"stop"`
}

// LiveCounter counts the objects of types of a KG that are alive, each type up to the bound given (a type of more is counted as its bound):
// it reads at most the bound of every type it is asked, and no other type.
type LiveCounter interface {
	LiveObjects(ctx context.Context, kg graph.KGID, bounds map[int]int) (map[int]int, error)
}

// GuardPolicy says which reasons stop a run. A reason whose code is accepted does not.
type GuardPolicy struct {
	name   string
	accept map[string]bool
	stops  func(GuardReason) bool
}

// CommandLinePolicy is the policy of the command line (ingestion-service.md 7.4): the person sees the result where they asked for it, so a run
// stops only for a mass loss and for a source none of whose datasets was read (every one of them left out whole).
func CommandLinePolicy(accept []string) (GuardPolicy, error) {
	return newGuardPolicy("command_line", accept, func(r GuardReason) bool {
		return r.Code == GuardMassLoss || (r.Code == GuardIncomplete && r.LeftOut == r.Datasets)
	})
}

// ServicePolicy is the policy of the service (I-8, D5): every reason stops the run, unless it is accepted.
func ServicePolicy(accept []string) (GuardPolicy, error) {
	return newGuardPolicy("service", accept, func(GuardReason) bool { return true })
}

func newGuardPolicy(name string, accept []string, stops func(GuardReason) bool) (GuardPolicy, error) {
	p := GuardPolicy{name: name, accept: map[string]bool{}, stops: stops}
	known := map[string]bool{}
	for _, c := range GuardCodes() {
		known[c] = true
	}
	for _, c := range accept {
		if !known[c] {
			return GuardPolicy{}, kernel.Errorf(kernel.CodeInvalidValue, "%q is not a reason the safeguards give: they are %v", c, GuardCodes())
		}
		p.accept[c] = true
	}
	return p, nil
}

// Stops says whether the policy stops a run for the reason.
func (p GuardPolicy) Stops(r GuardReason) bool {
	return p.stops != nil && !p.accept[r.Code] && p.stops(r)
}

// RunGuard is a guard that judges a run by more than its report: the marks it began with and the objects of the types it closes. The runner
// gives it that when its guard is one.
type RunGuard interface {
	Guard
	JudgeRun(ctx context.Context, in GuardInput) (GuardVerdict, error)
}

// Safeguard is the safeguards with a policy, and the counter of the objects that are alive.
type Safeguard struct {
	Policy GuardPolicy
	Live   LiveCounter
}

var _ RunGuard = (*Safeguard)(nil)

// Judge refuses: the safeguards need the marks and the objects alive, which a report does not have (the runner calls JudgeRun).
func (g *Safeguard) Judge(context.Context, RunReport) (GuardVerdict, error) {
	return GuardVerdict{}, kernel.Errorf(kernel.CodeInvalidValue, "the safeguards judge a run by JudgeRun, which is given its marks and its KG")
}

// JudgeRun finds the reasons of the run and stops it when the policy stops it for one of them. The verdict has every reason found.
func (g *Safeguard) JudgeRun(ctx context.Context, in GuardInput) (GuardVerdict, error) {
	if g.Live == nil || g.Policy.stops == nil {
		return GuardVerdict{}, kernel.Errorf(kernel.CodeInvalidValue, "the safeguards need a policy and a counter of the objects alive")
	}
	reasons, err := GuardReasons(ctx, in, g.Live)
	if err != nil {
		return GuardVerdict{}, err
	}
	v := GuardVerdict{Reasons: reasons}
	for i := range v.Reasons {
		v.Reasons[i].Stop = g.Policy.Stops(v.Reasons[i])
		v.Stop = v.Stop || v.Reasons[i].Stop
	}
	if v.Stop {
		v.Code = string(CodeGuardStop)
	}
	return v, nil
}

// GuardReasons finds the reasons of a run, in the order of GuardCodes and then of the types.
func GuardReasons(ctx context.Context, in GuardInput, live LiveCounter) ([]GuardReason, error) {
	out := []GuardReason{}
	if in.Marks.RulesChanged && !in.Marks.First {
		out = append(out, GuardReason{Code: GuardRulesChanged})
	}
	if in.Marks.SetChanged && !in.Marks.First {
		out = append(out, GuardReason{Code: GuardDefinitionsChanged})
	}
	if in.Marks.First {
		out = append(out, GuardReason{Code: GuardFirstApply})
	}
	if r, ok := incompleteReason(in); ok {
		out = append(out, r)
	}
	loss, err := massLoss(ctx, in, live)
	return append(out, loss...), err
}

// incompleteReason is the reason of the datasets of the source that were not read whole: a dataset the receiving has no line of was not
// given, one that is incomplete was left out whole, and one that is seen only was read without its absences.
func incompleteReason(in GuardInput) (GuardReason, bool) {
	got, since, events := map[string]string{}, map[string]bool{}, false
	for _, d := range in.Received {
		got[d.Dataset], since[d.Dataset] = d.Coverage, d.Read == ReadSince || d.Read == ReadEvents
		events = events || d.Read == ReadEvents
	}
	r := GuardReason{Code: GuardIncomplete, Datasets: len(in.Datasets)}
	for _, id := range in.Datasets {
		if _, given := got[id]; !given && events {
			continue // a run of events gives the datasets that have events: the others are not left out, they had no change to give
		}
		switch got[id] {
		case string(CoverageComplete):
		case string(CoverageSeenOnly):
			if !since[id] { // a read after a cursor is seen only by its design (REQ-124): it is no reason to stop
				r.SeenOnly++
			}
		default:
			r.LeftOut++
		}
	}
	return r, r.LeftOut+r.SeenOnly > 0
}

// massLoss is the reasons of the types whose closed objects are a mass loss. A type that closes fewer than MassLossFloor is not one and one
// that closes MassLossCount or more is one, whatever its size, so only the types in between are counted, and each up to ten times what it
// closes and one more: that is enough to tell whether what it closes is a tenth of it, and the count is exact when it is.
func massLoss(ctx context.Context, in GuardInput, live LiveCounter) ([]GuardReason, error) {
	byType := map[int]GuardClosed{}
	for _, c := range in.Closed {
		t := byType[c.TypeNo]
		t.TypeNo, t.Type, t.Rows = c.TypeNo, c.Type, t.Rows+c.Rows
		byType[c.TypeNo] = t
	}
	types := make([]int, 0, len(byType))
	bounds := map[int]int{}
	for no, c := range byType {
		types = append(types, no)
		if c.Rows >= MassLossFloor && c.Rows < MassLossCount {
			bounds[no] = c.Rows*100/MassLossPercent + 1
		}
	}
	sort.Ints(types)
	alive := map[int]int{}
	if len(bounds) > 0 {
		var err error
		if alive, err = live.LiveObjects(ctx, in.KG, bounds); err != nil {
			return nil, err
		}
	}
	var out []GuardReason
	for _, no := range types {
		c := byType[no]
		switch {
		case c.Rows >= MassLossCount:
			out = append(out, GuardReason{Code: GuardMassLoss, Type: c.Type, Closed: c.Rows})
		case bounds[no] > 0 && c.Rows*100 >= alive[no]*MassLossPercent:
			out = append(out, GuardReason{Code: GuardMassLoss, Type: c.Type, Closed: c.Rows, Live: alive[no]})
		}
	}
	return out, nil
}

// GuardKeeper keeps the reasons the safeguards found for a run they let go on (ADR-0154): the record of the run has them under "guard", as
// it has the reasons of a run they stopped (RunEnd.Verdict), each with whether it stopped the run, so that a reader of the run sees why it
// computed everything or what it was let go on with. The write names the attempt of the lease and is made while the run is computing, so
// a server that takes the run over and judges it again writes the same reasons again. A store of the runner that is not one (the fakes
// of the tests of the runner) keeps nothing; the store of the service is one (ingestsvc.Store).
type GuardKeeper interface {
	KeepGuard(ctx context.Context, lease RunLease, verdict string) error
}

// VerdictText is the reasons of a verdict as the record of a run keeps them (JSON), or "" when there are none.
func VerdictText(reasons []GuardReason) string {
	if len(reasons) == 0 {
		return ""
	}
	text, _ := json.Marshal(reasons) // codes, names and numbers are always written as JSON
	return string(text)
}

// GuardReasonsOf reads the reasons a record of a run keeps (VerdictText); a text that is not one gives none.
func GuardReasonsOf(verdict []byte) []GuardReason {
	var out []GuardReason
	if len(verdict) == 0 || json.Unmarshal(verdict, &out) != nil {
		return nil
	}
	return out
}
