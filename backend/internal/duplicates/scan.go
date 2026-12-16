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
	pc := &pass{kg: kg, snap: snap, facts: NewFacts(s.Reg, snap), seq: mark, opts: opts, res: &res}
	for _, id := range ids {
		if err := s.judgeObject(ctx, pc, id); err != nil {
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

// pass is what the judgement of the objects of one pass shares.
type pass struct {
	kg    graph.KGID
	snap  graph.Snapshot
	facts *Facts
	seq   int64
	opts  Options
	res   *PassResult
}

// judgeObject judges one changed object against the objects that share a fact with it.
func (s *Scanner) judgeObject(ctx context.Context, pc *pass, id graph.ObjectID) error {
	row, ok, err := pc.live(ctx, id)
	if err != nil || !ok {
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
	mine, err := pc.facts.Of(ctx, j, row)
	if err != nil {
		return err
	}
	others, err := s.sharing(ctx, pc, j, mine, id)
	if err != nil {
		return err
	}
	for _, other := range others {
		if err := s.judgePair(ctx, pc, j, mine, id, other); err != nil {
			return err
		}
	}
	return nil
}

// judgePair judges a changed object against another one that shares a value with it.
func (s *Scanner) judgePair(ctx context.Context, pc *pass, j model.IdentityJudge, mine model.IdentityFacts, id, other graph.ObjectID) error {
	orow, ok, err := pc.live(ctx, other)
	if err != nil || !ok {
		return err
	}
	theirs, err := pc.facts.Of(ctx, j, orow)
	if err != nil {
		return err
	}
	return s.record(ctx, pc, j.Type, id, other, j.Judge(mine, theirs))
}

// live reads an object that is in the KG at the read point of the pass.
func (pc *pass) live(ctx context.Context, id graph.ObjectID) (graph.ObjectRow, bool, error) {
	row, ok, err := pc.snap.Object(ctx, id)
	return row, ok && row.SeqTo == 0, err
}

// blocks collects the objects that share a value with an object, and leaves out a value that too many objects share.
type blocks struct {
	s      *Scanner
	typeID model.ObjectTypeID
	self   graph.ObjectID
	limit  int
	found  map[string]graph.ObjectID
	shared int
}

func (b *blocks) ask(ctx context.Context, fact, value string) error {
	ids, err := b.s.Index.Find(ctx, b.typeID, fact, value, b.limit+1)
	if err != nil {
		return err
	}
	if len(ids) > b.limit {
		b.shared++
		return nil
	}
	for _, id := range ids {
		if id != b.self {
			b.found[id.String()] = id
		}
	}
	return nil
}

// sharing finds the objects that have a value in common with the facts, and counts the values that too many objects share.
func (s *Scanner) sharing(ctx context.Context, pc *pass, j model.IdentityJudge, mine model.IdentityFacts, self graph.ObjectID) ([]graph.ObjectID, error) {
	b := &blocks{s: s, typeID: j.Type, self: self, limit: pc.opts.MaxBlock, found: map[string]graph.ObjectID{}}
	for _, line := range j.Groups {
		for _, ka := range line {
			for _, v := range mine.Keys[ka] {
				for _, kb := range line {
					if err := b.ask(ctx, KeyFact(kb), v); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	for _, ev := range j.Evidence {
		for _, v := range mine.Evidence[ev.ID] {
			if err := b.ask(ctx, SignFact(ev.ID), v); err != nil {
				return nil, err
			}
		}
	}
	pc.res.Shared += b.shared
	keys := make([]string, 0, len(b.found))
	for k := range b.found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]graph.ObjectID, len(keys))
	for i, k := range keys {
		out[i] = b.found[k]
	}
	return out, nil
}

func (s *Scanner) record(ctx context.Context, pc *pass, t model.ObjectTypeID, x, y graph.ObjectID, v model.IdentityVerdict) error {
	switch v.Kind {
	case model.VerdictConflict:
		pc.res.Conflicts++
		return nil
	case model.VerdictSame, model.VerdictPossiblySame:
	default:
		return nil
	}
	a, b := Pair(x, y)
	c := Candidate{ID: CandidateID(t.String(), a, b), Type: t.String(), A: a, B: b, Verdict: v.Kind, Score: v.Score, Evidence: v.Matched,
		FirstSeq: pc.seq, LastSeq: pc.seq, State: StateOpen}
	d, err := s.Store.Decision(ctx, pc.kg, c.Type, a, b)
	if err != nil {
		return err
	}
	if d != "" {
		c.State, c.Decision = StateDecided, d
	}
	if err := s.Store.Upsert(ctx, pc.kg, c); err != nil {
		return fmt.Errorf("keep the candidate: %w", err)
	}
	pc.res.Candidates++
	return nil
}
