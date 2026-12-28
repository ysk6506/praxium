package duplicates

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// scanAhead is how many objects the scan reads ahead at once: one read and one transaction for many objects in place of several for each.
const scanAhead = 500

// Ask is one lookup of the scan: the objects of a type that have the value for a fact (Index.Find).
type Ask struct {
	Type        model.ObjectTypeID
	Fact, Value string
}

// BulkIndex is an optional capability of an Index: many lookups in one read. The answer has one list for each ask, in the order of the asks, each as Find gives it.
type BulkIndex interface {
	FindEach(ctx context.Context, asks []Ask, limit int) ([][]graph.ObjectID, error)
}

// OpenBook is an optional capability of a Store: which of the objects are in an open candidate, so that the scan makes stale only where there is something to.
type OpenBook interface {
	OpenOf(ctx context.Context, kg graph.KGID, ids []graph.ObjectID) (map[graph.ObjectID]bool, error)
}

// ahead is what a pass has read ahead for the objects it judges next. What is not here is read one at a time, so an adapter without the bulk capabilities is read as
// before.
type ahead struct {
	rows   map[graph.ObjectID]*graph.ObjectRow // nil: the object is not live at the read point
	idents map[graph.ObjectID][]graph.IdentifierRecord
	found  map[Ask][]graph.ObjectID
	// asked are the objects whose open candidates were looked up; open are those that have one, also the ones made since.
	asked, open map[graph.ObjectID]bool
}

// readAhead replaces what was read ahead by what the judgement of the objects needs: their rows and identifiers, what the lookups find, the objects found and which
// of the objects have an open candidate.
func (s *Scanner) readAhead(ctx context.Context, pc *pass, ids []graph.ObjectID) error {
	pc.ahead = ahead{rows: map[graph.ObjectID]*graph.ObjectRow{}, idents: map[graph.ObjectID][]graph.IdentifierRecord{}, found: map[Ask][]graph.ObjectID{},
		asked: map[graph.ObjectID]bool{}, open: map[graph.ObjectID]bool{}}
	if err := pc.read(ctx, ids); err != nil {
		return err
	}
	if err := s.findAhead(ctx, pc, ids); err != nil {
		return err
	}
	book, ok := s.Store.(OpenBook)
	if !ok {
		return nil
	}
	open, err := book.OpenOf(ctx, pc.kg, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		pc.ahead.asked[id], pc.ahead.open[id] = true, open[id]
	}
	return nil
}

// judgeAll judges the objects, reading ahead for some hundreds at a time. After each one it asks full (when there is one) whether to stop, and gives the object it
// stopped at; the zero ID means all were judged.
func (s *Scanner) judgeAll(ctx context.Context, pc *pass, ids []graph.ObjectID, full func() bool) (graph.ObjectID, error) {
	for len(ids) > 0 {
		now := ids[:min(len(ids), scanAhead)]
		ids = ids[len(now):]
		if err := s.readAhead(ctx, pc, now); err != nil {
			return graph.ObjectID{}, err
		}
		for _, id := range now {
			if err := s.judgeObject(ctx, pc, id); err != nil {
				return graph.ObjectID{}, err
			}
			pc.res.Seen++
			if full != nil && full() {
				return id, nil
			}
		}
	}
	return graph.ObjectID{}, nil
}

// read reads the rows and the identifiers of the objects that are not read yet.
func (pc *pass) read(ctx context.Context, ids []graph.ObjectID) error {
	bulk, ok := pc.snap.(graph.BulkReader)
	if !ok {
		return nil
	}
	var want []graph.ObjectID
	for _, id := range ids {
		if _, known := pc.ahead.rows[id]; !known {
			pc.ahead.rows[id] = nil
			want = append(want, id)
		}
	}
	if len(want) == 0 {
		return nil
	}
	rows, err := bulk.ObjectsByID(ctx, want)
	if err != nil {
		return err
	}
	for id, row := range rows {
		row := row
		pc.ahead.rows[id] = &row
	}
	lister, ok := pc.snap.(graph.BulkIdentifierLister)
	if !ok {
		return nil
	}
	recs, err := lister.IdentifiersOfEach(ctx, want)
	if err != nil {
		return err
	}
	for _, id := range want {
		pc.ahead.idents[id] = recs[id]
	}
	return nil
}

// findAhead makes the lookups of the objects in one read, and reads the objects they find.
func (s *Scanner) findAhead(ctx context.Context, pc *pass, ids []graph.ObjectID) error {
	ix, ok := s.Index.(BulkIndex)
	if !ok {
		return nil
	}
	var asks []Ask
	seen := map[Ask]bool{}
	for _, id := range ids {
		j, _, mine, ok, err := s.factsOf(ctx, pc, id)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		for _, a := range asksOf(j, mine) {
			if !seen[a] {
				seen[a] = true
				asks = append(asks, a)
			}
		}
	}
	found, err := ix.FindEach(ctx, asks, pc.opts.MaxBlock+1)
	if err != nil {
		return err
	}
	var others []graph.ObjectID
	for i, a := range asks {
		pc.ahead.found[a] = found[i]
		if len(found[i]) <= pc.opts.MaxBlock {
			others = append(others, found[i]...)
		}
	}
	return pc.read(ctx, others)
}

// asksOf are the lookups for the facts of an object: the keys of the lines and the signs that can make a candidate alone (model.IdentityJudge.SearchEvidence); the
// others are judged when the pair is found by those.
func asksOf(j model.IdentityJudge, mine model.IdentityFacts) []Ask {
	var out []Ask
	for _, line := range j.Groups {
		for _, ka := range line {
			for _, v := range mine.Keys[ka] {
				for _, kb := range line {
					out = append(out, Ask{Type: j.Type, Fact: KeyFact(kb), Value: v})
				}
			}
		}
	}
	for _, ev := range j.SearchEvidence() {
		for _, v := range mine.Evidence[ev.ID] {
			out = append(out, Ask{Type: j.Type, Fact: SignFact(ev.ID), Value: v})
		}
	}
	return out
}

// find is the lookup of one ask: what was read ahead, else the index.
func (s *Scanner) find(ctx context.Context, pc *pass, a Ask, limit int) ([]graph.ObjectID, error) {
	if ids, ok := pc.ahead.found[a]; ok {
		return ids, nil
	}
	return s.Index.Find(ctx, a.Type, a.Fact, a.Value, limit)
}

// stale makes the open candidates of an object stale except those of keep; an object that is known to have none is left.
func (s *Scanner) stale(ctx context.Context, pc *pass, id graph.ObjectID, keep []string) error {
	if pc.ahead.asked[id] && !pc.ahead.open[id] {
		return nil
	}
	return s.Store.StaleExcept(ctx, pc.kg, id, keep, pc.now)
}
