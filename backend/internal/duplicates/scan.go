package duplicates

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// Options are the limits of one pass of the scan (ADR-0242 decision 2). They are settings and the values are guesses that are not measured.
type Options struct {
	// MaxObjects is how many changed objects a pass looks at.
	MaxObjects int
	// MaxTime is how long a pass goes on after it has begun: it stops after the chunk of changes it is at.
	MaxTime time.Duration
	// MaxBlock is how many objects may share a value before the value is a shared one (a common address, a default) and says nothing.
	MaxBlock int
	// MaxPerType is how many candidates a type may have; the candidates after it are not kept and the scan says so (CapReached).
	MaxPerType int
	// ChunkLimit is how many applied chunks are read at once.
	ChunkLimit int
}

// DefaultOptions are the limits a server starts with.
func DefaultOptions() Options {
	return Options{MaxObjects: 50000, MaxTime: 30 * time.Second, MaxBlock: 20, MaxPerType: 100000, ChunkLimit: 200}
}

func (o Options) fill() Options {
	d := DefaultOptions()
	if o.MaxObjects <= 0 {
		o.MaxObjects = d.MaxObjects
	}
	if o.MaxTime <= 0 {
		o.MaxTime = d.MaxTime
	}
	if o.MaxBlock <= 0 {
		o.MaxBlock = d.MaxBlock
	}
	if o.MaxPerType <= 0 {
		o.MaxPerType = d.MaxPerType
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
	// Clock times a pass and dates the candidates that go stale; nil is the system clock.
	Clock kernel.Clock
	// Keys gives the key provider a KG's evidence is hashed with (ADR-0244); nil keeps the hashes without a key, as the tests do.
	Keys func(ctx context.Context, kg graph.KGID) (graph.KeyProvider, error)
}

func (s *Scanner) now() time.Time {
	if s.Clock == nil {
		return kernel.SystemClock{}.Now()
	}
	return s.Clock.Now()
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

// chunkIDs are the objects the entries of one applied chunk name.
type chunkIDs struct {
	seq int64
	ids []graph.ObjectID
}

// Pass looks at the objects that changed after the watermark, up to the limits, and moves the watermark. A pass that stops in the middle
// (the process died) is done again from the watermark and finds the same candidates, which the store overwrites.
func (s *Scanner) Pass(ctx context.Context, kg graph.KGID) (PassResult, error) {
	opts := s.Opts.fill()
	started := s.now()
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
	groups, mark, more, err := s.changed(ctx, kg, st.Watermark, head.ReadableThrough, opts)
	if err != nil {
		return res, err
	}
	snap, err := s.Reader.Snapshot(ctx, graph.ReadPoint{KG: kg, Kind: graph.ReadSeq, Seq: mark})
	if err != nil {
		return res, err
	}
	pc := s.newPass(kg, snap, mark, opts, &res)
	watermark := st.Watermark
	for i, g := range groups {
		if err := s.judgeAll(ctx, pc, g.ids); err != nil {
			return res, err
		}
		watermark = g.seq
		if i+1 < len(groups) && s.now().Sub(started) >= opts.MaxTime {
			more = true
			break
		}
	}
	if !more {
		watermark = mark
	}
	return res, s.finish(ctx, kg, st, pc, passEnd{watermark: watermark, started: started, more: more})
}

func (s *Scanner) newPass(kg graph.KGID, snap graph.Snapshot, seq int64, opts Options, res *PassResult) *pass {
	pc := &pass{kg: kg, snap: snap, facts: NewFacts(s.Reg, snap), seq: seq, opts: opts, res: res, now: s.now(), counts: map[string]int{}, capped: map[string]bool{}}
	if one := pc.facts.idents; one != nil {
		pc.facts.idents = func(ctx context.Context, id graph.ObjectID) ([]graph.IdentifierRecord, error) {
			if recs, ok := pc.ahead.idents[id]; ok {
				return recs, nil
			}
			return one(ctx, id)
		}
	}
	return pc
}

// passEnd is where a pass ended: the change number it read to, when it began, and whether objects are left for the next one.
type passEnd struct {
	watermark int64
	started   time.Time
	more      bool
}

// finish keeps the state of the scan after a pass and lets go of the candidates that have been stale long enough.
func (s *Scanner) finish(ctx context.Context, kg graph.KGID, st ScanState, pc *pass, e passEnd) error {
	res := pc.res
	watermark, started, more := e.watermark, e.started, e.more
	if _, err := s.Store.Purge(ctx, kg, pc.now.Add(-PurgeAfter)); err != nil {
		return err
	}
	st.Watermark, st.Passes = watermark, st.Passes+1
	st.Shared, st.Conflicts = st.Shared+int64(res.Shared), st.Conflicts+int64(res.Conflicts)
	for t := range pc.capped {
		if !slices.Contains(st.CapReached, t) {
			st.CapReached = append(st.CapReached, t)
		}
	}
	sort.Strings(st.CapReached)
	end := s.now()
	st.Last = PassSummary{At: end, Seen: res.Seen, Candidates: res.Candidates, Shared: res.Shared, Conflicts: res.Conflicts, Millis: end.Sub(started).Milliseconds()}
	res.Watermark, res.More = watermark, more
	return s.Store.SetState(ctx, kg, st)
}

// changed lists the objects added, changed or retired in the chunks after the watermark, a group for each chunk, and the last change number it read all of.
// An object is in the group of the first chunk that names it; a retired object is listed too, so that its candidates go stale.
func (s *Scanner) changed(ctx context.Context, kg graph.KGID, after, through int64, opts Options) ([]chunkIDs, int64, bool, error) {
	seen := map[string]bool{}
	var groups []chunkIDs
	total := 0
	mark := after
	for mark < through {
		chunks, err := s.Feed.AppliedChanges(ctx, kg, mark, opts.ChunkLimit)
		if err != nil {
			return nil, mark, false, err
		}
		if len(chunks) == 0 {
			return groups, through, false, nil
		}
		for _, ch := range chunks {
			if ch.Batch.Seq > through {
				return groups, mark, false, nil
			}
			if total >= opts.MaxObjects {
				return groups, mark, true, nil
			}
			g := chunkIDs{seq: ch.Batch.Seq}
			for _, e := range ch.Entries {
				if e.Entity != "object" || seen[e.ID] {
					continue
				}
				id, err := kernel.ParseID[graph.ObjectKind](e.ID)
				if err != nil {
					return nil, mark, false, err
				}
				seen[e.ID] = true
				g.ids = append(g.ids, id)
			}
			groups = append(groups, g)
			total += len(g.ids)
			mark = ch.Batch.Seq
		}
	}
	return groups, mark, false, nil
}

// judgeAll judges the objects, reading ahead for some hundreds at a time.
func (s *Scanner) judgeAll(ctx context.Context, pc *pass, ids []graph.ObjectID) error {
	for len(ids) > 0 {
		now := ids[:min(len(ids), scanAhead)]
		ids = ids[len(now):]
		if err := s.readAhead(ctx, pc, now); err != nil {
			return err
		}
		for _, id := range now {
			if err := s.judgeObject(ctx, pc, id); err != nil {
				return err
			}
			pc.res.Seen++
		}
	}
	return nil
}

// pass is what the judgement of the objects of one pass shares.
type pass struct {
	kg    graph.KGID
	snap  graph.Snapshot
	facts *Facts
	seq   int64
	opts  Options
	res   *PassResult
	now   time.Time
	// counts are the candidates a type has (read once, then counted up); capped are the types that reached their limit in this pass.
	counts map[string]int
	capped map[string]bool
	// hash is the hash of the evidence values, made when the first candidate of the pass needs it.
	hash func(typeID, name, value string) string
	// ahead is what was read for the objects judged next.
	ahead ahead
}

// judgeObject judges one changed object against the objects that share a fact with it. An object that is no longer in the KG, or whose evidence is gone, has
// no open candidate left.
func (s *Scanner) judgeObject(ctx context.Context, pc *pass, id graph.ObjectID) error {
	j, row, mine, ok, err := s.factsOf(ctx, pc, id)
	if err != nil {
		return err
	}
	if !ok {
		if _, there, err := pc.live(ctx, id); err != nil || there {
			return err
		}
		return s.stale(ctx, pc, id, nil)
	}
	others, err := s.sharing(ctx, pc, j, mine, id)
	if err != nil {
		return err
	}
	keep := []string{}
	for _, other := range others {
		cid, err := s.judgePair(ctx, pc, j, pairFacts{row: row, facts: mine}, other)
		if err != nil {
			return err
		}
		if cid != "" {
			keep = append(keep, cid)
		}
	}
	return s.stale(ctx, pc, id, keep)
}

// factsOf are the judge, the row and the facts of an object; ok is false for an object that is not there or whose type has no judge.
func (s *Scanner) factsOf(ctx context.Context, pc *pass, id graph.ObjectID) (model.IdentityJudge, graph.ObjectRow, model.IdentityFacts, bool, error) {
	var none model.IdentityFacts
	row, ok, err := pc.live(ctx, id)
	if err != nil || !ok {
		return model.IdentityJudge{}, row, none, false, err
	}
	ot, ok := s.Reg.ObjectTypeByNo(row.TypeNo)
	if !ok {
		return model.IdentityJudge{}, row, none, false, nil
	}
	j, ok := s.Reg.IdentityJudgeOf(ot.ID)
	if !ok {
		return j, row, none, false, nil
	}
	mine, err := pc.facts.Of(ctx, j, row)
	return j, row, mine, err == nil, err
}

// pairFacts is an object of a pair with what is known of it.
type pairFacts struct {
	row   graph.ObjectRow
	facts model.IdentityFacts
}

// judgePair judges a changed object against another one that shares a value with it and keeps the candidate it makes, whose id it gives ("" for none).
func (s *Scanner) judgePair(ctx context.Context, pc *pass, j model.IdentityJudge, mine pairFacts, other graph.ObjectID) (string, error) {
	orow, ok, err := pc.live(ctx, other)
	if err != nil || !ok {
		return "", err
	}
	theirs, err := pc.facts.Of(ctx, j, orow)
	if err != nil {
		return "", err
	}
	return s.record(ctx, pc, j.Type, mine, pairFacts{row: orow, facts: theirs}, j.Judge(mine.facts, theirs))
}

// live reads an object that is in the KG at the read point of the pass.
func (pc *pass) live(ctx context.Context, id graph.ObjectID) (graph.ObjectRow, bool, error) {
	if got, known := pc.ahead.rows[id]; known {
		if got == nil {
			return graph.ObjectRow{}, false, nil
		}
		return *got, got.SeqTo == 0, nil
	}
	row, ok, err := pc.snap.Object(ctx, id)
	return row, ok && row.SeqTo == 0, err
}

// blocks collects the objects that share a value with an object, and leaves out a value that too many objects share.
type blocks struct {
	s      *Scanner
	pc     *pass
	self   graph.ObjectID
	limit  int
	found  map[string]graph.ObjectID
	shared int
}

func (b *blocks) ask(ctx context.Context, a Ask) error {
	ids, err := b.s.find(ctx, b.pc, a, b.limit+1)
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
	b := &blocks{s: s, pc: pc, self: self, limit: pc.opts.MaxBlock, found: map[string]graph.ObjectID{}}
	for _, a := range asksOf(j, mine) {
		if err := b.ask(ctx, a); err != nil {
			return nil, err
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

// record keeps the candidate a verdict makes and gives its id; a conflict and a pair of no verdict make none. A type that has its limit of candidates keeps no
// new one and says so.
func (s *Scanner) record(ctx context.Context, pc *pass, t model.ObjectTypeID, x, y pairFacts, v model.IdentityVerdict) (string, error) {
	switch v.Kind {
	case model.VerdictConflict:
		pc.res.Conflicts++
		return "", nil
	case model.VerdictSame, model.VerdictPossiblySame:
	default:
		return "", nil
	}
	if x.row.ID.String() > y.row.ID.String() {
		x, y = y, x
	}
	hash, err := s.hasher(ctx, pc)
	if err != nil {
		return "", err
	}
	c := Candidate{ID: CandidateID(t.String(), x.row.ID, y.row.ID), Type: t.String(), A: x.row.ID, B: y.row.ID, Verdict: v.Kind, Score: v.Score,
		Evidence: evidenceOf(hash, t.String(), v.Matched, x.facts, y.facts), Sources: SourcesOf(x.row.SourceRefs, y.row.SourceRefs),
		FirstSeq: pc.seq, LastSeq: pc.seq, State: StateOpen}
	d, err := s.Store.Decision(ctx, pc.kg, c.Type, c.A, c.B)
	if err != nil {
		return "", err
	}
	if d != "" {
		c.State, c.Decision = StateDecided, d
	}
	room, err := s.hasRoom(ctx, pc, c)
	if err != nil || !room {
		return "", err
	}
	if err := s.Store.Upsert(ctx, pc.kg, c); err != nil {
		return "", fmt.Errorf("keep the candidate: %w", err)
	}
	pc.res.Candidates++
	if pc.ahead.open != nil && c.State == StateOpen {
		pc.ahead.open[c.A], pc.ahead.open[c.B] = true, true
	}
	return c.ID, nil
}

// hasRoom says whether the candidate may be kept: one that is there already always may, a new one only while its type is under its limit.
func (s *Scanner) hasRoom(ctx context.Context, pc *pass, c Candidate) (bool, error) {
	if _, there, err := s.Store.Get(ctx, pc.kg, c.ID); err != nil || there {
		return true, err
	}
	n, ok := pc.counts[c.Type]
	if !ok {
		var err error
		if n, err = s.Store.Count(ctx, pc.kg, Filter{Type: c.Type}, pc.opts.MaxPerType); err != nil {
			return false, err
		}
	}
	if n >= pc.opts.MaxPerType {
		pc.counts[c.Type], pc.capped[c.Type] = n, true
		return false, nil
	}
	pc.counts[c.Type] = n + 1
	return true, nil
}

// hasher is the hash of the values of the evidence of a pass: under the key of the KG when the scanner has keys, else without one.
func (s *Scanner) hasher(ctx context.Context, pc *pass) (func(typeID, name, value string) string, error) {
	if pc.hash != nil {
		return pc.hash, nil
	}
	if s.Keys == nil {
		pc.hash = ValueHash
		return pc.hash, nil
	}
	keys, err := s.Keys(ctx, pc.kg)
	if err != nil {
		return nil, err
	}
	kg := pc.kg
	if _, err := KeyedValueHash(keys, kg, "", "", ""); err != nil { // a key that cannot hash is found here, once, and not at each value
		return nil, err
	}
	pc.hash = func(typeID, name, value string) string {
		h, _ := KeyedValueHash(keys, kg, typeID, name, value)
		return h
	}
	return pc.hash, nil
}

// evidenceOf names what matched and keeps a hash of the value of each, never the value: the value is one both objects have, taken from what the
// matched names hold on each side.
func evidenceOf(hash func(typeID, name, value string) string, typeID string, matched []string, a, b model.IdentityFacts) []Evidence {
	valuesOf := func(f model.IdentityFacts, names []string) []string {
		var out []string
		for _, n := range names {
			out = append(out, f.Keys[n]...)
			out = append(out, f.Evidence[n]...)
		}
		return out
	}
	theirs := map[string]bool{}
	for _, v := range valuesOf(b, matched) {
		theirs[v] = true
	}
	out := make([]Evidence, 0, len(matched))
	for _, n := range matched {
		ev := Evidence{Name: n}
		common := []string{}
		for _, v := range valuesOf(a, []string{n}) {
			if theirs[v] {
				common = append(common, v)
			}
		}
		if len(common) > 0 {
			sort.Strings(common)
			ev.ValueHash = hash(typeID, n, common[0])
		}
		out = append(out, ev)
	}
	return out
}
