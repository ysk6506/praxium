package duplicates

import (
	"context"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The work that puts the KG in line with the decisions of the definitions (ADR-0242 decision 4, the job dupapply). It is a loop of desired against applied: the desired state
// is the rows of the exceptions at the head of the definitions, the applied state is what the KG and the ledger of the merges say. A pass looks at both and does what is
// missing, one pair at a time, so a server that died and starts again goes on from what is there and no step is done twice.

// The states of the application of a decision, as a person reads them of the candidate.
const (
	ApplyWaiting = "waiting_for_lease"
	ApplyApplied = "applied"
	// ApplyRunning is a decision that was applied to the KG and whose range is not computed again yet (ADR-0265).
	ApplyRunning      = "applying"
	ApplyTooLarge     = "too_large"
	ApplyBlocked      = "blocked"
	ApplyContradicted = "decision_contradicted"
)

// The kinds of problem the apply reports of a pair.
const (
	ProblemMergeValueDiffers   = "merge_value_differs"
	ProblemDecisionContradicts = "decision_contradicted"
	ProblemMergeRefused        = "merge_refused"
)

// RefusedParentMerged is the reason (the place of merge_refused) a decision of different about two children is refused with while their parents are one object.
const RefusedParentMerged = "parent_merged"

// StateMergedWithoutDecision is the state of a candidate whose objects were merged and whose decision is no longer in the definitions (the row was taken out): the merge stays
// (definitions 8-2) and a split needs a decision of different.
const StateMergedWithoutDecision = "merged_without_decision"

// ApplyProblem is a thing the apply found, as a place and a grade, never a value.
type ApplyProblem struct {
	Kind     string `json:"kind"`
	Location string `json:"location"`
	Grade    string `json:"grade,omitempty"`
	// Lines are the key lines a refused split cannot give to a side (key_origin_unclear): a person gives them in the decision of different (ADR-0255 decision 4).
	Lines []KeyLine `json:"key_lines,omitempty"`
}

// Decision is a row of the exceptions of a type at the head of the definitions.
type Decision struct {
	TypeID, TypeName string
	// Set is the number of the set of the definitions the row was read from; it is what the audit says of where the decision came from.
	Set int
	Row ExceptionRow
}

// Decisions gives the rows of the exceptions at the head of the definitions of the server.
type Decisions interface {
	Rows(ctx context.Context) ([]Decision, error)
}

// The states of a record of a merge.
const (
	MergeMerged = "merged"
	MergeSplit  = "split"
)

// MergeRecord is what the ledger keeps of a merge (dup_merge): who went into whom, at which change number, and the identifiers that moved, which a split gives back.
type MergeRecord struct {
	Type, Survivor, Absorbed, State string
	MergeSeq, SplitSeq              int64
	Identifiers                     []graph.IdentifierRecord
	// Recontexted says the children of the absorbed object have had the lines under the survivor that Recontext makes (ADR-0263).
	Recontexted bool
	// Recomputed says the range of the merge or the split was computed again from the records (ADR-0265); a record of a release before it has not had that work.
	Recomputed bool
	// Cause is the absorbed object of the merge of the parents that made this merge of two children with one key; empty for a merge a decision asked for.
	Cause string
	// Collisions are the pairs of children that the merge found with one key and that have to be merged.
	Collisions []Collision
	// Born says the identification of a run made one object of the keys of the two (ADR-0242 decision 3): no object was moved into another (born.go).
	Born bool
}

// Collision is a pair of children with one key under the merged parent: Survivor stood under the survivor, Absorbed under the absorbed parent.
type Collision struct {
	Type     string `json:"type"`
	Survivor string `json:"survivor"`
	Absorbed string `json:"absorbed"`
}

// ApplyKey is what a pair is kept by in the ledger of the application: the type of its decision and its two objects.
type ApplyKey struct {
	TypeID string
	A, B   graph.ObjectID
}

// Ledger is where the merges and the state of their application are kept. An adapter keeps them in the database; Merged and Split also move the index of the identification
// of the KG, which the ledger and the index share a database for.
type Ledger interface {
	Records(ctx context.Context, kg graph.KGID) ([]MergeRecord, error)
	// Merged writes the record of a merge that was applied to the KG and moves the lines of the identification index of the absorbed object to the survivor. It does the
	// same again without harm.
	Merged(ctx context.Context, kg graph.KGID, rec MergeRecord) error
	// Split gives the lines of the index the merge moved back to the absorbed object, marks the records of the absorbed object as starting records of the next compute and
	// marks the record as split. It does the same again without harm.
	Split(ctx context.Context, kg graph.KGID, absorbed string, seq int64) error
	// Recontext makes, for the children whose key has the absorbed object of a merged record for a parent, the lines under the survivor (the object the absorbed one went into, at
	// the end of the chain of merges), and writes the list of what it made in the record, which a split takes away. A line that the survivor has already, of another child, is
	// not made: the two children are written in the record as a collision, which the job merges. It does nothing for a record that has the list already, so a second call
	// is harmless, and it deletes nothing.
	Recontext(ctx context.Context, kg graph.KGID, rec MergeRecord, rules KeyRules) (RecontextResult, error)
	// MarkScope marks the records of the range of the merges and splits as not solved, so that the next run reads them again (ADR-0265).
	MarkScope(ctx context.Context, kg graph.KGID, recs []MergeRecord) error
	// Recomputed writes that the ranges were computed again; the decisions that waited for it are applied.
	Recomputed(ctx context.Context, kg graph.KGID, recs []MergeRecord) error
	// Born records a join that was made without a record (born.go): the absorbed object in the registry, the identity event and the record. made is false when there is
	// nothing to record (the absorbed object lives, or a merge of it stands).
	Born(ctx context.Context, kg graph.KGID, rec MergeRecord) (made bool, err error)
	// Unfed are the objects, of the ids given, that no record is under.
	Unfed(ctx context.Context, kg graph.KGID, ids []string) ([]string, error)
	// HeldLines are the lines of the index the objects of the chain hold, each with whether the record of the merge has it, whether it was made after the merge and the source
	// whose change made it.
	HeldLines(ctx context.Context, kg graph.KGID, rec MergeRecord, chain []string) ([]HeldLine, error)
	// SetKeys makes the lines given the lines of the record, so that Split gives exactly them back to the absorbed object. It does the same again without harm.
	SetKeys(ctx context.Context, kg graph.KGID, rec MergeRecord, lines []LateLine) error
	// MoveLinkRefs makes the records that stand under links stand under the links that took their place (LinkMove), after a split gave links back. It does the same again without
	// harm.
	MoveLinkRefs(ctx context.Context, kg graph.KGID, moves []LinkMove) error
	// SetApply says how far the application of a pair is; an empty state forgets it.
	SetApply(ctx context.Context, kg graph.KGID, key ApplyKey, state string, problems []ApplyProblem) error
	// KeyHolders are the live objects of the type that the index of the identification gives a key with one of the signatures (in hexadecimal).
	KeyHolders(ctx context.Context, kg graph.KGID, typeNo int, sigs []string) ([]string, error)
	// MarkMergedWithoutDecision sets or clears the state of a candidate of a merged pair that no decision asks for.
	MarkMergedWithoutDecision(ctx context.Context, kg graph.KGID, typeID string, a, b graph.ObjectID, on bool) error
}

// ApplyView is how far the application of a pair is, as the read of a candidate tells it.
type ApplyView struct {
	State    string
	Problems []ApplyProblem
}

// Auditor gives the audit line of an applied decision, merge or split: the event and the pairs of names and values (never a value of an object).
type Auditor func(event string, attrs ...any)

// Reconciler is the job.
type Reconciler struct {
	Reg       func() *model.Registry
	Reader    graph.Reader
	Writer    *graph.Applier
	Decisions Decisions
	Ledger    Ledger
	Cands     Store
	Placer    func() Placer
	Audit     Auditor
	Clock     kernel.Clock
	MaxLinks  int
	// KeyHash is how the identification signs a key; with it a split tells the key lines of the two sides apart (ADR-0255). Without it a split gives back the lines the merge moved.
	KeyHash KeyHasher
	// Values makes the values of the two objects of a split and of the merged object from the records that stand under them, by the rule of the ingestion (ADR-0255 decision
	// 3): what a read sees between the batch of the decision and the computing of the range, and what says that a split gives back an object no record is under.
	Values ValueComputer
	// Recompute runs a run that reads no source and computes again the records that are not solved, and applies it; done is false when it cannot be done now (the next pass
	// tries again). Without it the merges and splits are not computed again.
	Recompute func(ctx context.Context, kg graph.KGID) (done bool, err error)
	// Repeats bounds how often one range is computed again; nil puts no bound.
	Repeats *Repeats
}

// Summary says what a pass did.
type Summary struct {
	Merged, Split, Waiting, Refused, Contradicted, Mirrored int
	// Recontexted is how many lines of the index the pass gave to the children of merged parents, and Collided how many pairs of children it merged because the survivor had a
	// child of the same key already (ADR-0263, ADR-0265).
	Recontexted, Collided int
	// Recomputed is how many merges and splits had their range computed again (ADR-0265).
	Recomputed int
}

func (r *Reconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return kernel.SystemClock{}.Now()
}

func (r *Reconciler) audit(event string, attrs ...any) {
	if r.Audit != nil {
		r.Audit(event, attrs...)
	}
}

// Pass does one pass over a KG: the decided state of the candidates follows the definitions, then each pair whose decision is not applied is applied.
func (r *Reconciler) Pass(ctx context.Context, kg graph.KGID) (Summary, error) {
	var sum Summary
	rows, err := r.Decisions.Rows(ctx)
	if err != nil {
		return sum, err
	}
	recs, err := r.Ledger.Records(ctx, kg)
	if err != nil {
		return sum, err
	}
	if err := r.mend(ctx, kg, recs, &sum); err != nil {
		return sum, err
	}
	w := newWork(rows, recs)
	if sum.Mirrored, err = r.mirror(ctx, kg, w); err != nil {
		return sum, err
	}
	for _, d := range w.decisions() {
		if err := r.decide(ctx, kg, w, d, &sum); err != nil {
			return sum, err
		}
	}
	asked := w.asked
	if w, err = r.collide(ctx, kg, rows, &sum); err != nil {
		return sum, err
	}
	w.asked = asked
	if err := r.markUndecided(ctx, kg, w); err != nil {
		return sum, err
	}
	return sum, r.recompute(ctx, kg, rows, &sum)
}

// work is what a pass reads once: the rows by pair, and the merges by the object they absorbed.
type work struct {
	rows     []Decision
	byPair   map[string]Decision
	absorbed map[string]MergeRecord
	// records are the merges of the ledger in any state, by the object they absorbed.
	records map[string]MergeRecord
	// asked are the absorbed objects of the merges a decision is about.
	asked map[string]bool
}

// absorbedIDs are the absorbed objects of the merges that stand, in a fixed order.
func (w *work) absorbedIDs() []string {
	out := make([]string, 0, len(w.absorbed))
	for id := range w.absorbed {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func newWork(rows []Decision, recs []MergeRecord) *work {
	w := &work{rows: rows, byPair: map[string]Decision{}, absorbed: map[string]MergeRecord{}, records: map[string]MergeRecord{}, asked: map[string]bool{}}
	for _, d := range rows {
		w.byPair[d.Row.Key()] = d
	}
	for _, rec := range recs {
		w.records[rec.Absorbed] = rec
		if rec.State == MergeMerged {
			w.absorbed[rec.Absorbed] = rec
		}
	}
	return w
}

// decisions are the rows in a fixed order (by the type and the pair), so a pass does the same things in the same order.
func (w *work) decisions() []Decision {
	out := append([]Decision(nil), w.rows...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].TypeName != out[j].TypeName {
			return out[i].TypeName < out[j].TypeName
		}
		return out[i].Row.Key() < out[j].Row.Key()
	})
	return out
}

// canon follows the merges: an object that went into another is that other (and that one may have gone into a third).
func (w *work) canon(id string) string {
	for i := 0; i < 64; i++ {
		rec, ok := w.absorbed[id]
		if !ok {
			return id
		}
		id = rec.Survivor
	}
	return id
}

// pairIDs parses the two ids of a row.
func pairIDs(row ExceptionRow) (a, b graph.ObjectID, err error) {
	if len(row.Pair) != 2 {
		return a, b, kernel.Errorf(kernel.CodeInvalidValue, "a row has no pair")
	}
	if a, err = kernel.ParseID[graph.ObjectKind](row.Pair[0]); err != nil {
		return a, b, err
	}
	b, err = kernel.ParseID[graph.ObjectKind](row.Pair[1])
	return a, b, err
}

// Mirror makes the decided state of the candidates what the rows say and writes nothing to the KG: what a decision does to the KG is computed by its runs (ADR-0266
// decision 6).
func (r *Reconciler) Mirror(ctx context.Context, kg graph.KGID, rows []Decision) error {
	_, err := r.mirror(ctx, kg, newWork(rows, nil))
	return err
}

// mirror makes the decided state of the candidates what the rows say: a pair with a row is decided as the row says, and a pair that was decided by a row that is gone is
// open again. The candidate store holds no decision of its own (ADR-0242 decision 3).
func (r *Reconciler) mirror(ctx context.Context, kg graph.KGID, w *work) (int, error) {
	want := map[string]bool{}
	n := 0
	for _, d := range w.rows {
		a, b, err := pairIDs(d.Row)
		if err != nil {
			continue
		}
		want[CandidateID(d.TypeID, a, b)] = true
		if old, err := r.Cands.Decision(ctx, kg, d.TypeID, a, b); err != nil {
			return n, err
		} else if old == d.Row.Verdict {
			continue
		}
		if err := r.Cands.Decide(ctx, kg, d.TypeID, a, b, d.Row.Verdict); err != nil {
			return n, err
		}
		n++
		if _, merged := w.mergeOf(d.Row); d.Row.Verdict == VerdictDifferent && !merged {
			r.audit("duplicate_decision_applied", "kg", kg.String(), "definition_set", d.Set, "pair", d.Row.Pair, "verdict", d.Row.Verdict, "reason_length", utf8.RuneCountInString(d.Row.Reason))
		}
	}
	return n, r.reopenGone(ctx, kg, want)
}

// reopenGone opens again the candidates a row decided that no row decides now. The pages go on from the place the one before ended at (the score and the id), as the list
// asks for, because a candidate that is opened again leaves the list the pages are cut from.
func (r *Reconciler) reopenGone(ctx context.Context, kg graph.KGID, want map[string]bool) error {
	var last *Candidate
	for {
		f, after := Filter{State: StateDecided}, ""
		if last != nil {
			score := last.Score
			f.AfterScore, after = &score, last.ID
		}
		page, err := r.Cands.List(ctx, kg, f, after, 200)
		if err != nil {
			return err
		}
		for _, c := range page {
			if want[c.ID] {
				continue
			}
			if err := r.Cands.Decide(ctx, kg, c.Type, c.A, c.B, ""); err != nil {
				return err
			}
		}
		if len(page) < 200 {
			return nil
		}
		last = &page[len(page)-1]
	}
}

// markUndecided gives the state merged_without_decision to the candidates of the merges no row is about now, and takes it from those a row is about.
func (r *Reconciler) markUndecided(ctx context.Context, kg graph.KGID, w *work) error {
	for _, rec := range w.absorbed {
		if rec.Cause != "" {
			continue // the merge of two children that their parents made: it is not a pair a person is asked about
		}
		s, err := kernel.ParseID[graph.ObjectKind](rec.Survivor)
		if err != nil {
			continue
		}
		a, err := kernel.ParseID[graph.ObjectKind](rec.Absorbed)
		if err != nil {
			continue
		}
		_, has := w.byPair[PairKey(rec.Survivor, rec.Absorbed)]
		if err := r.Ledger.MarkMergedWithoutDecision(ctx, kg, rec.Type, s, a, !has && !w.asked[rec.Absorbed]); err != nil {
			return err
		}
	}
	return nil
}
