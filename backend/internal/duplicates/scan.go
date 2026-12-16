package duplicates

import (
	"context"
	"fmt"
	"sort"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Options are the limits of one pass of the scan (ADR-0242 decision 2). They are settings and the values are guesses that are not measured.
type Options struct {
	// MaxObjects is how many changed objects a pass looks at.
	MaxObjects int
	// MaxBlock is how many objects may share a value before the value is a shared one (a common address, a default) and says nothing.
	MaxBlock int
	// ChunkLimit is how many applied chunks are read at once.
	ChunkLimit int
}

// DefaultOptions are the limits a server starts with.
func DefaultOptions() Options { return Options{MaxObjects: 50000, MaxBlock: 20, ChunkLimit: 200} }

func (o Options) fill() Options {
	d := DefaultOptions()
	if o.MaxObjects <= 0 {
		o.MaxObjects = d.MaxObjects
	}
	if o.MaxBlock <= 0 {
		o.MaxBlock = d.MaxBlock
	}
	if o.ChunkLimit <= 0 {
		o.ChunkLimit = d.ChunkLimit
	}
	return o
}

// Scanner is the scan of one KG: it follows the change number and judges each changed object against the objects that share a value with it.
type Scanner struct {
	Reg    *model.Registry
	Reader graph.Reader
	Feed   graph.Feed
	Index  Index
	Store  Store
	Opts   Options
}

// PassResult says what a pass did.
type PassResult struct {
	Seen       int
	Candidates int
	Shared     int
	Conflicts  int
	Watermark  int64
	// More is true when the pass stopped at its limit and there are changes left.
	More bool
}

// Pass looks at the objects that changed after the watermark, up to the limit, and moves the watermark. A pass that stops in the middle
// (the process died) is done again from the watermark and finds the same candidates, which the store overwrites.
func (s *Scanner) Pass(ctx context.Context, kg graph.KGID) (PassResult, error) {
	opts := s.Opts.fill()
	st, err := s.Store.State(ctx, kg)
	if err != nil {
		return PassResult{}, err
	}
	head, err := s.Reader.Head(ctx, kg)
	if err != nil {
		return PassResult{}, err
	}
	res := PassResult{Watermark: st.Watermark}
	if st.Watermark >= head.ReadableThrough {
		return res, nil
	}
	ids, mark, more, err := s.changed(ctx, kg, st.Watermark, head.ReadableThrough, opts)
	if err != nil {
		return res, err
	}
	snap, err := s.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: mark})
	if err != nil {
		return res, err
	}
	facts := NewFacts(s.Reg, snap)
	for _, id := range ids {
		if err := s.judgeObject(ctx, kg, snap, facts, id, mark, opts, &res); err != nil {
			return res, err
		}
		res.Seen++
	}
	st.Watermark, st.Passes = mark, st.Passes+1
	st.Shared, st.Conflicts = st.Shared+int64(res.Shared), st.Conflicts+int64(res.Conflicts)
	res.Watermark, res.More = mark, more
	return res, s.Store.SetState(ctx, kg, st)
}

// changed lists the objects added or changed in the chunks after the watermark and the last change number it read all of.
func (s *Scanner) changed(ctx context.Context, kg graph.KGID, after, through int64, opts Options) ([]graph.ObjectID, int64, bool, error) {
	seen := map[string]bool{}
	var ids []graph.ObjectID
	mark := after
	for mark < through {
		chunks, err := s.Feed.AppliedChanges(ctx, kg, mark, opts.ChunkLimit)
		if err != nil {
			return nil, mark, false, err
		}
		if len(chunks) == 0 {
			return ids, through, false, nil
		}
		for _, ch := range chunks {
			if ch.Batch.Seq > through {
				return ids, mark, false, nil
			}
			if len(ids) >= opts.MaxObjects {
				return ids, mark, true, nil
			}
			for _, e := range ch.Entries {
				if e.Entity != "object" || e.Change == graph.ChangeRetired || seen[e.ID] {
					continue
				}
				id, err := kernel.ParseID[graph.ObjectKind](e.ID)
				if err != nil {
					return nil, mark, false, err
				}
				seen[e.ID] = true
				ids = append(ids, id)
			}
			mark = ch.Batch.Seq
		}
	}
	return ids, mark, false, nil
}

// judgeObject judges one changed object against the objects that share a fact with it.
func (s *Scanner) judgeObject(ctx context.Context, kg graph.KGID, snap graph.Snapshot, facts *Facts, id graph.ObjectID, seq int64, opts Options, res *PassResult) error {
	row, ok, err := snap.Object(ctx, id)
	if err != nil || !ok || row.SeqTo != 0 {
		return err
	}
	ot, ok := s.Reg.ObjectTypeByNo(row.TypeNo)
	if !ok {
		return nil
	}
	j, ok := s.Reg.IdentityJudgeOf(ot.ID)
	if !ok {
		return nil
	}
	mine, err := facts.Of(ctx, j, row)
	if err != nil {
		return err
	}
	others, shared, err := s.sharing(ctx, j, mine, id, opts)
	if err != nil {
		return err
	}
	res.Shared += shared
	for _, other := range others {
		orow, ok, err := snap.Object(ctx, other)
		if err != nil || !ok || orow.SeqTo != 0 {
			if err != nil {
				return err
			}
			continue
		}
		theirs, err := facts.Of(ctx, j, orow)
		if err != nil {
			return err
		}
		if err := s.record(ctx, kg, ot.ID, id, other, j.Judge(mine, theirs), seq, res); err != nil {
			return err
		}
	}
	return nil
}

// sharing finds the objects that have a value in common with the facts, and counts the values that too many objects share.
func (s *Scanner) sharing(ctx context.Context, j model.IdentityJudge, mine model.IdentityFacts, self graph.ObjectID, opts Options) ([]graph.ObjectID, int, error) {
	found := map[string]graph.ObjectID{}
	shared := 0
	ask := func(fact, value string) error {
		ids, err := s.Index.Find(ctx, j.Type, fact, value, opts.MaxBlock+1)
		if err != nil {
			return err
		}
		if len(ids) > opts.MaxBlock {
			shared++
			return nil
		}
		for _, id := range ids {
			if id != self {
				found[id.String()] = id
			}
		}
		return nil
	}
	for _, line := range j.Groups {
		for _, ka := range line {
			for _, v := range mine.Keys[ka] {
				for _, kb := range line {
					if err := ask(KeyFact(kb), v); err != nil {
						return nil, 0, err
					}
				}
			}
		}
	}
	for _, ev := range j.Evidence {
		for _, v := range mine.Evidence[ev.ID] {
			if err := ask(SignFact(ev.ID), v); err != nil {
				return nil, 0, err
			}
		}
	}
	keys := make([]string, 0, len(found))
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]graph.ObjectID, len(keys))
	for i, k := range keys {
		out[i] = found[k]
	}
	return out, shared, nil
}

func (s *Scanner) record(ctx context.Context, kg graph.KGID, t model.ObjectTypeID, x, y graph.ObjectID, v model.IdentityVerdict, seq int64, res *PassResult) error {
	switch v.Kind {
	case model.VerdictConflict:
		res.Conflicts++
		return nil
	case model.VerdictSame, model.VerdictPossiblySame:
	default:
		return nil
	}
	a, b := Pair(x, y)
	c := Candidate{ID: CandidateID(t.String(), a, b), Type: t.String(), A: a, B: b, Verdict: v.Kind, Score: v.Score, Evidence: v.Matched,
		FirstSeq: seq, LastSeq: seq, State: StateOpen}
	if d, err := s.Store.Decision(ctx, kg, c.Type, a, b); err != nil {
		return err
	} else if d != "" {
		c.State, c.Decision = StateDecided, d
	}
	if err := s.Store.Upsert(ctx, kg, c); err != nil {
		return fmt.Errorf("keep the candidate: %w", err)
	}
	res.Candidates++
	return nil
}
