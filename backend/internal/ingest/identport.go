package ingest

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The third step of the new ingestion flow (ADR-0086, ADR-0108): which object each record of the run is. The records are the ones
// the comparison (step 2) made a reason for and the ones whose references are still not solved. The step reads the keys the records
// give (from the rows received, or made again by Go from the cells a raw record keeps), finds them in the identification index,
// groups the records that share a key and gives every group an object. This file is the port a state machine drives it by, and the
// part of the work that is Go's; nothing here knows a database.

// The limits of the step (starting values, ingestion-at-scale-identity.md 2.2 and 2.3).
const (
	// DefaultIdentifyRounds is how many rounds a run goes through before the records whose parents are still not found are left.
	DefaultIdentifyRounds = 16
	// DefaultIdentifyTurns is how many turns the search for the groups of one round takes before the groups that are not known to be
	// whole are left unresolved. A turn follows a chain of keys by jumps, so the turns fall, but they depend on the diameter of the group; what the turns do not end Go ends (SettleMax).
	DefaultIdentifyTurns = 40
	// DefaultSettlePairs is the most pairs of a record and a feed that Go holds in memory to end the search for the groups that the turns
	// did not end. A pair is a number and its keys (about 200 bytes of memory with its share of the tables of the union), so 200,000
	// pairs are about 40 MB and the work takes less than a second (ADR-0108). Above it the groups are left, as before.
	DefaultSettlePairs = 200_000
	// DefaultIdentifyPages is how many pages of the rows received a unit copies the keys of.
	DefaultIdentifyPages = 8
	// MaxIdentifyFeeds is how many feeds a mapping may have for the step: a record and a feed are one number (record * 1024 + feed).
	MaxIdentifyFeeds = 1024
)

// IdentifyKey is the place of a key of a feed in two orders: the order the feed tries its keys in (Ord) and the order the model gives
// the keys of the type, whose first key names a new object (ModelOrd).
type IdentifyKey struct {
	Ord      int
	ModelOrd int
	// Strong says that the model holds the key strong: a record that would join two values of it is refused (ADR-0266 decision 2.4).
	Strong bool `json:",omitempty"`
	// Contexts name the parents of the contexts of the key in the order it has them (the link type, the type of the parent and the name of the key of the parent that the mapping
	// gives): no value of a record, so that the problem of a parent that is not found can say which one it is (ADR-0263).
	Contexts []string
}

// IdentifyFeed is what the identification needs to know of a feed that the rows received do not say. The number of a feed is its
// place in the mapping of its source, so the table of the feeds is by source and feed: a record is read by the feeds of its own source.
type IdentifyFeed struct {
	// SrcNo is the number of the source whose mapping the feed is of.
	SrcNo int64
	Feed  int
	// ID is the id of the feed in its mapping, by which a representative record of a decision is told.
	ID string `json:",omitempty"`
	// TypeNo is the number of the object type of the feed.
	TypeNo int
	// Creates says that a record of the feed may make an object. A feed that does not only finds the objects there are.
	Creates bool
	// Retires says that the feed may retire the objects it makes: the references its records give to the objects are retirable, and an
	// object that no open record supports any more and that has such a reference is a candidate for retirement (Expander).
	Retires bool
	// NameCol is the place of the cell the name of the object is read from among the cells of a record, or -1 when it is not known
	// (the feed gives no name, or reads a dataset a refinement makes).
	NameCol int
	Keys    []IdentifyKey
	// ContextLinks are the numbers of the link types the contexts of the keys are of: what stands on a parent is told by these links too, since the index of the keys
	// holds only the parent of the first context (ADR-0262, ADR-0265).
	ContextLinks []int `json:",omitempty"`
	// ContextParents are the numbers of the types the contexts of the keys name as parents.
	ContextParents []int `json:",omitempty"`
}

// IdentifyStart is what begins the identification: the feeds, the limits and the sizes of a unit (0 is the default). The feeds are the
// ones of every source whose plan is given, the source of the run first of them: a record that was left unresolved by another run is
// identified by the feeds of its own source, and a source whose plan is not given is not touched.
type IdentifyStart struct {
	// Full makes every open record of the sources whose plan is given, kept under the declaration its dataset has now, a record of the run
	// that is identified again from its cells (the identification of everything, ADR-0130): after a restore, a discard or a change of the
	// definitions the identification index and the references are not trusted as they are. It goes with ExpandStart.Full.
	Full bool
	// Recheck makes the problems the definitions give the cells of a record (a key that cannot be formed, a wrong cell of a feed that makes
	// objects) again for the records of the run's source whose keys Go makes again (ADR-0146): the definitions changed since the source
	// applied last, so the ones the records got when they were received are not the definitions' any more. It goes with Full.
	Recheck bool
	// Dormant are the references that wait for a source that is not collected and that the run cannot resolve (PlanBundle.DormantRefs): the records
	// whose only unresolved references they are are not starting records of the run, and are counted instead (IdentifyCounts.Dormant). It is not used
	// by an identification of everything.
	Dormant []WaitingRef
	// KeyLinks are, by source, how many link definitions of its plan find the other end of a link by a key the To side gives (the definitions
	// numbered below Defs; the links a context declares come after them and find their end another way). A reference to an end whose key no
	// reference of the To side gives is a starting record only when the run can make that key appear, and a run that changes the To side
	// does, by the expansion (ADR-0234). It is empty for an identification of everything.
	KeyLinks []KeyLinks
	// Waiting are the references that wait for a source that is not collected (PlanBundle.WaitingRefs), whether the run can resolve them or not: a link
	// end among them is read as ever, because the run sets what it makes of it aside (WaitingKeeper) and the end that is not read would not be.
	Waiting []WaitingRef
	Feeds   []IdentifyFeed
	// Exceptions are the decisions of people about pairs of objects (PlanBundle.WithExceptions): a pair that is one thing joins two keys, a pair that is two things
	// keeps a record from holding both (ADR-0242 decision 3).
	Exceptions []IdentityException
	// DecisionsKnown says that Exceptions are all the decisions there are (PlanBundle.WithExceptions): the identification then computes again what the decisions that
	// changed or were withdrawn are about, and tells what came of each (ADR-0266 decision 6). DecisionSet is the number of the definition set they were read from.
	// PropertyNames names the values of the types the decisions are about, by "typeNo.attrNo", and their identity keys, by "typeNo.k" and the place of the key in the
	// model: what a merge tells of the values that differ.
	PropertyNames  map[string]string
	DecisionsKnown bool
	DecisionSet    int64
	// Schemes are the numbers the rows received name the identifier schemes by, and the names the identifiers are kept by.
	Schemes    map[string]int
	BucketRows int
	Pages      int
	Rounds     int
	Turns      int
	// SettleMax is the most pairs Go ends the search for the groups of a round for (0 is DefaultSettlePairs).
	SettleMax int
	// SettlePut is how many pairs a write of the labels Go found takes (0 is the default, 5,000): a test makes it small, so that the
	// labels of a chain take several writes (ADR-0116).
	SettlePut int
}

// KeyLinks is the number of the link definitions of a source's plan that find their other end by a key of the To side.
type KeyLinks struct {
	SrcNo int64
	Defs  int
}

// Validate checks what the step cannot begin without.
func (s IdentifyStart) Validate() error {
	type feedAt struct {
		src  int64
		feed int
	}
	if err := s.validRecheck(); err != nil {
		return err
	}
	seen := map[feedAt]bool{}
	for _, f := range s.Feeds {
		switch {
		case f.Feed < 0 || f.Feed >= MaxIdentifyFeeds:
			return kernel.Errorf(kernel.CodeInvalidValue, "the identification takes feeds numbered 0 to %d, not %d", MaxIdentifyFeeds-1, f.Feed)
		case seen[feedAt{f.SrcNo, f.Feed}]:
			return kernel.Errorf(kernel.CodeInvalidValue, "the feed %d of the source %d is named twice", f.Feed, f.SrcNo)
		case s.BucketRows < 0 || s.Pages < 0 || s.Rounds < 0 || s.Turns < 0 || s.SettleMax < 0 || s.SettlePut < 0:
			return kernel.Errorf(kernel.CodeInvalidValue, "the sizes and the limits of the identification are not negative")
		}
		seen[feedAt{f.SrcNo, f.Feed}] = true
	}
	return nil
}

// validRecheck refuses to make the problems of the definitions again in an identification that is not of everything: the records it does not
// read again would keep the problems of the former definitions.
func (s IdentifyStart) validRecheck() error {
	if s.Recheck && !s.Full {
		return kernel.Errorf(kernel.CodeInvalidValue, "the problems of the definitions are made again only by an identification of everything")
	}
	return nil
}

// IdentifyNeed says what the unit the run is at waits for from Go.
type IdentifyNeed string

// The things a unit may wait for: nothing (the database does the unit), the keys of records that are made again from their cells, or
// the ids of the objects a round makes under a parent.
const (
	NeedNothing IdentifyNeed = ""
	NeedRebuild IdentifyNeed = "rebuild"
	NeedAsk     IdentifyNeed = "ask"
	// NeedSettle is the end of a search for the groups that its turns did not end: Go reads the pairs of the groups that are not whole
	// and tells which of them are one group.
	NeedSettle IdentifyNeed = "settle"
)

// IdentifyPlace is where the identification of a run stands.
type IdentifyPlace struct {
	Stage    RunStage
	Begun    bool
	Finished bool
	// Phase is the work (seed, keys, rebuild, rounds, claims, finish), Round and Turn say where in the rounds it is.
	Phase string
	Round int
	Turn  int
	Need  IdentifyNeed
}

// Done says whether every unit is done.
func (p IdentifyPlace) Done() bool { return p.Begun && p.Finished }

// RebuildRow is a record whose keys Go makes again from its cells: they are in the order of the columns of the dataset.
type RebuildRow struct {
	Rid     int64
	SrcNo   int64
	Dataset string
	Key     string
	Fields  []string
}

// RebuildPage is the records a unit waits for the keys of. A page that has no row is a unit that has nothing to do.
type RebuildPage struct {
	Unit int
	Rows []RebuildRow
}

// RebuiltRow is the keys, the ends of the links and the claims Go made of one record.
type RebuiltRow struct {
	Rid     int64
	Keys    []StageKey
	Parents []StageParent
	Ends    []StageEnd
	Claims  []StageClaim
	// Problems are the problems the receiving finds of the same cells by the definitions of now: a feed that forms no key, a wrong cell of
	// a feed that makes objects. The store keeps them only in an identification that makes them again (IdentifyStart.Recheck).
	Problems []RebuiltProblem
}

// RebuiltProblem is a problem of a record Go read again: the feed it is of (its number in the mapping), the kind, the field and why.
type RebuiltProblem struct {
	Feed   int
	Kind   string
	Field  string
	Reason string
}

// AskRow is a new object whose key has a context: its parent is found, and Go makes its id and says whether it has a name.
type AskRow struct {
	Round     int
	Label     int64
	Rid       int64
	SrcNo     int64
	Dataset   string
	Key       string
	Fields    []string
	Feed      int
	Ord       int
	ParentRef string
}

// Answer is what Go says of a new object under a parent: its id, or that it has no name and is not made.
type Answer struct {
	Round   int
	Label   int64
	Ref     string
	Missing bool
}

// SettlePair is a pair of a record and a feed that is in a group the turns did not end, with the keys it has (each as one text).
type SettlePair struct {
	Pid  int64
	Keys []string
}

// SettlePage is a page of the pairs of the groups that are not whole, the groups with their labels in a range of the labels: Next is
// where to go on from, Done says there is no more, and Written is the last pair whose label a run that was stopped wrote already.
type SettlePage struct {
	Pairs   []SettlePair
	Next    int64
	Done    bool
	Written int64
}

// SettledPair is the label a group of pairs got: the smallest pair of the group.
type SettledPair struct {
	Pid   int64
	Label int64
}

// SettleEnd says how a page of settled pairs ends the work: Last is the last page, and Skipped says that Go wrote none because the
// pairs were more than it holds (the groups are left, as when no end is looked for).
type SettleEnd struct {
	Last    bool
	Skipped bool
}

// IdentifyCounts is what the identification did, in the numbers a report shows.
type IdentifyCounts struct {
	Seeded int `json:"seeded"`
	// Everything is the records the identification of everything made records of the run (the ones that were not already).
	Everything int `json:"everything,omitempty"`
	Rebuilt    int `json:"rebuilt"`
	Skipped    int `json:"skipped"`
	Rounds     int `json:"rounds"`
	Bound      int `json:"bound"`
	NewObjects int `json:"new_objects"`
	NewKeys    int `json:"new_keys"`
	Dropped    int `json:"dropped"`
	// Left is how many records of the references that are not solved were not looked at, because no plan was given for their source.
	Left int `json:"left"`
	// Unsettled is how many pairs of a record and a feed a round did not bind, because the search for their groups was stopped by its
	// limit before it was done: they are left as references that are not solved.
	Unsettled  int `json:"unsettled"`
	Unresolved int `json:"unresolved"`
	Lost       int `json:"lost_claims"`
}

// Identifier is the port of the identification. Every write names the attempt of the lease, and a write whose attempt is not the
// run's any more is refused with CodeRunLeaseLost and changes nothing, as for RunLedger. A unit and the place that moves past it
// are one transaction, so a unit is done once or not at all and a run that is taken over goes on from the next unit.
//
// BeginIdentify starts the step of a run whose comparison is done; it empties nothing. IdentifyStep does the unit the place says (a
// place that waits for Go is refused with CodeRunStage). RebuildPage gives the records of a unit that waits for rebuilt keys, and
// PutRebuilt takes them and moves on; AskPage and PutAnswers do the same for the objects under a parent.
type Identifier interface {
	BeginIdentify(ctx context.Context, lease RunLease, start IdentifyStart) error
	IdentifyPlace(ctx context.Context, no int64) (IdentifyPlace, error)
	IdentifyStep(ctx context.Context, lease RunLease) error
	RebuildPage(ctx context.Context, lease RunLease) (RebuildPage, error)
	PutRebuilt(ctx context.Context, lease RunLease, unit int, rows []RebuiltRow) error
	SettleRead(ctx context.Context, lease RunLease, after int64) (SettlePage, error)
	PutSettled(ctx context.Context, lease RunLease, rows []SettledPair, end SettleEnd) error
	AskPage(ctx context.Context, lease RunLease) ([]AskRow, error)
	PutAnswers(ctx context.Context, lease RunLease, answers []Answer) error
	IdentifyReport(ctx context.Context, no int64) (IdentifyCounts, error)
}

// KeyMaker is what Go does for the identification.
type KeyMaker interface {
	// Rebuild makes the keys of the records of one dataset of one source from their cells.
	Rebuild(srcNo int64, dataset string, rows []RebuildRow) ([]RebuiltRow, error)
	// Answer makes the id of a new object under a parent and says whether it has a name.
	Answer(row AskRow) (Answer, error)
}

// RunIdentify does the whole identification of a run, or what is left of it: it begins it when it has not begun, and does the units
// from where the run is, giving the rows to the key maker where a unit waits for it. The context is looked at between units.
func RunIdentify(ctx context.Context, d Identifier, lease RunLease, start IdentifyStart, keys KeyMaker) (IdentifyCounts, error) {
	if err := start.Validate(); err != nil {
		return IdentifyCounts{}, err
	}
	place, err := d.IdentifyPlace(ctx, lease.No)
	if err != nil {
		return IdentifyCounts{}, err
	}
	if place.Stage != RunComputing {
		return IdentifyCounts{}, kernel.Errorf(CodeRunStage, "the run %d is %s: the identification is the work of a run that is computing", lease.No, place.Stage)
	}
	if !place.Begun {
		if err := d.BeginIdentify(ctx, lease, start); err != nil {
			return IdentifyCounts{}, err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return IdentifyCounts{}, err
		}
		if place, err = d.IdentifyPlace(ctx, lease.No); err != nil {
			return IdentifyCounts{}, err
		}
		if place.Done() {
			return d.IdentifyReport(ctx, lease.No)
		}
		if err := doUnit(ctx, d, lease, place.Need, keys, start); err != nil {
			return IdentifyCounts{}, err
		}
	}
}

func doUnit(ctx context.Context, d Identifier, lease RunLease, need IdentifyNeed, keys KeyMaker, start IdentifyStart) error {
	switch need {
	case NeedRebuild:
		page, err := d.RebuildPage(ctx, lease)
		if err != nil {
			return err
		}
		rows, err := rebuildByDataset(keys, page.Rows)
		if err != nil {
			return err
		}
		return d.PutRebuilt(ctx, lease, page.Unit, rows)
	case NeedSettle:
		return settleGroupsBy(ctx, d, lease, start.SettleMax, start.SettlePut)
	case NeedAsk:
		asks, err := d.AskPage(ctx, lease)
		if err != nil {
			return err
		}
		answers := make([]Answer, 0, len(asks))
		sk, _ := keys.(ShapeKeeper)
		for _, a := range asks {
			if sk != nil {
				if _, misfit := sk.Misfit(a.SrcNo, a.Dataset, len(a.Fields)); misfit {
					answers = append(answers, Answer{Round: a.Round, Label: a.Label, Missing: true})
					continue
				}
			}
			ans, err := keys.Answer(a)
			if err != nil {
				return err
			}
			answers = append(answers, ans)
		}
		return d.PutAnswers(ctx, lease, answers)
	}
	return d.IdentifyStep(ctx, lease)
}

// ShapeKeeper is a KeyMaker that can tell a record whose cells are not the columns of its dataset as declared now (identkeys.go, Misfit). The
// identification gives such a record no key and keeps its problem, and does not hand it to Rebuild or Answer, which refuse it: a record kept
// under an earlier declaration must not fail the run (ADR-0237).
type ShapeKeeper interface {
	Misfit(srcNo int64, dataset string, cells int) ([]RebuiltProblem, bool)
}

// rebuildByDataset gives the rows to the key maker by source and dataset, and gives back what it made in the order of the rows.
func rebuildByDataset(keys KeyMaker, rows []RebuildRow) ([]RebuiltRow, error) {
	type group struct {
		src     int64
		dataset string
	}
	var order []group
	by := map[group][]RebuildRow{}
	for _, r := range rows {
		g := group{r.SrcNo, r.Dataset}
		if _, ok := by[g]; !ok {
			order = append(order, g)
		}
		by[g] = append(by[g], r)
	}
	var out []RebuiltRow
	sk, _ := keys.(ShapeKeeper)
	for _, g := range order {
		rows := by[g]
		if sk != nil {
			var fit []RebuildRow
			for _, r := range rows {
				if problems, misfit := sk.Misfit(g.src, g.dataset, len(r.Fields)); misfit {
					out = append(out, RebuiltRow{Rid: r.Rid, Problems: problems})
					continue
				}
				fit = append(fit, r)
			}
			if rows = fit; len(rows) == 0 {
				continue
			}
		}
		made, err := keys.Rebuild(g.src, g.dataset, rows)
		if err != nil {
			return nil, err
		}
		out = append(out, made...)
	}
	return out, nil
}
