package duplicates

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// The objects whose records give one value of a key that neither has (ADR-0266 decision 2.4). The scan does not find them: they have other values of a strong key, which
// the judge calls two things. A person may know better, so they are put out as candidates of their own.

// DisputedKey is the name of the evidence that says the value of a key of the two objects is disputed; the other evidence of the candidate names the key.
const DisputedKey = "disputed_key"

// Dispute is a value that is nobody's: the type of the objects, the name of the key, what stands for the value (never the value itself) and the objects that claim it.
type Dispute struct {
	Type    model.ObjectTypeID
	Key     string
	Value   string
	Objects []graph.ObjectID
}

// DisputeSource reads the values of a KG that are nobody's now.
type DisputeSource interface {
	Disputes(ctx context.Context) ([]Dispute, error)
}

// Disputed keeps the candidates of the disputed values in line with what is disputed now: a pair that has no candidate gets one, one that has one keeps it, and an open
// candidate of a dispute that is gone goes stale. It follows the passes of the scan, which know nothing of disputes and let such a candidate go stale when they judge one
// of its objects again.
func (s *Scanner) Disputed(ctx context.Context, kg graph.KGID, source DisputeSource) error {
	disputes, err := source.Disputes(ctx)
	if err != nil {
		return err
	}
	open, err := s.Store.List(ctx, kg, Filter{State: StateOpen, Evidence: DisputedKey}, "", 0)
	if err != nil || len(disputes)+len(open) == 0 {
		return err
	}
	head, err := s.Reader.Head(ctx, kg)
	if err != nil {
		return err
	}
	snap, err := s.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: head.ReadableThrough})
	if err != nil {
		return err
	}
	pc := s.newPass(kg, snap, head.ReadableThrough, s.Opts.fill(), &PassResult{})
	pairs, err := s.disputedPairs(ctx, pc, disputes)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(pairs)) {
		if err := s.keepDisputed(ctx, pc, pairs[id]); err != nil {
			return err
		}
	}
	for _, c := range open {
		if _, still := pairs[c.ID]; still {
			continue
		}
		c.State, c.StaleAt = StateStale, pc.now
		if err := s.Store.Upsert(ctx, kg, c); err != nil {
			return fmt.Errorf("let the candidate of a dispute that is gone go stale: %w", err)
		}
	}
	return nil
}

// disputedPairs makes the candidates the disputes ask for, by id, with the evidence of every disputed value of the pair. A value that more objects claim than a value
// may be shared by (Options.MaxBlock) says nothing of any two of them.
func (s *Scanner) disputedPairs(ctx context.Context, pc *pass, disputes []Dispute) (map[string]Candidate, error) {
	out := map[string]Candidate{}
	if len(disputes) == 0 {
		return out, nil
	}
	hash, err := s.hasher(ctx, pc)
	if err != nil {
		return nil, err
	}
	for _, d := range disputes {
		if len(d.Objects) > pc.opts.MaxBlock {
			continue
		}
		objects := slices.Clone(d.Objects)
		slices.SortFunc(objects, func(a, b graph.ObjectID) int { return strings.Compare(a.String(), b.String()) })
		typeID := d.Type.String()
		sum := hash(typeID, d.Key, d.Value)
		for i, a := range objects {
			for _, b := range objects[i+1:] {
				id := CandidateID(typeID, a, b)
				c, ok := out[id]
				if !ok {
					c = Candidate{ID: id, Type: typeID, A: a, B: b, Verdict: model.VerdictPossiblySame, Score: model.DefaultMinScore, State: StateOpen,
						FirstSeq: pc.seq, LastSeq: pc.seq}
				}
				c.Evidence = append(c.Evidence, Evidence{Name: DisputedKey, ValueHash: sum}, Evidence{Name: d.Key, ValueHash: sum})
				out[id] = c
			}
		}
	}
	for id, c := range out {
		slices.SortFunc(c.Evidence, compareEvidence)
		c.Evidence = slices.Compact(c.Evidence)
		out[id] = c
	}
	return out, nil
}

func compareEvidence(a, b Evidence) int {
	return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.ValueHash, b.ValueHash))
}

// keepDisputed writes the candidate of a dispute unless the pair has one that stands: one a person decided, one the scan found by what the objects share, or the same
// one as before.
func (s *Scanner) keepDisputed(ctx context.Context, pc *pass, c Candidate) error {
	old, there, err := s.Store.Get(ctx, pc.kg, c.ID)
	if err != nil || (there && standsFor(old, c)) {
		return err
	}
	alive, err := s.describe(ctx, pc, &c)
	if err != nil || !alive {
		return err
	}
	room, err := s.hasRoom(ctx, pc, c)
	if err != nil || !room {
		return err
	}
	if err := s.Store.Upsert(ctx, pc.kg, c); err != nil {
		return fmt.Errorf("keep the candidate of a dispute: %w", err)
	}
	return nil
}

// describe gives the candidate the sources of its two objects and what a person decided of the pair, and says whether both objects are still in the KG.
func (s *Scanner) describe(ctx context.Context, pc *pass, c *Candidate) (bool, error) {
	x, okA, err := pc.live(ctx, c.A)
	if err != nil {
		return false, err
	}
	y, okB, err := pc.live(ctx, c.B)
	if err != nil || !okA || !okB {
		return false, err
	}
	c.Sources = SourcesOf(x.SourceRefs, y.SourceRefs)
	d, err := s.Store.Decision(ctx, pc.kg, c.Type, c.A, c.B)
	if d != "" {
		c.State, c.Decision = StateDecided, d
	}
	return true, err
}

// standsFor says that the candidate that is kept need not be written again for the dispute.
func standsFor(old, now Candidate) bool {
	switch old.State {
	case StateDecided:
		return true
	case StateStale:
		return false
	}
	ofScan := !slices.ContainsFunc(old.Evidence, func(e Evidence) bool { return e.Name == DisputedKey })
	if ofScan {
		return true
	}
	had := slices.Clone(old.Evidence)
	slices.SortFunc(had, compareEvidence)
	return slices.Equal(had, now.Evidence)
}
