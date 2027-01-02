package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The identification of the records of a run, on PostgreSQL (ingest.Identifier, ADR-0108). The run record keeps where it stands: the
// job in calc_job (CalcJobIdentify), the units done in calc_part, and under "identify" in the counts the whole of the place below.
// A unit writes its rows and moves the place in one transaction, so there is no statement that takes rows away to go on after a stop:
// the server that takes the run over finds the place at the next unit.

var _ ingest.Identifier = (*Store)(nil)

// The phases of the identification, in the order they are done.
const (
	phaseSeed    = "seed"    // the records whose references are not solved join the records of the run
	phaseKeys    = "keys"    // the keys, ends and claims of the rows received go to the computation
	phaseRebuild = "rebuild" // Go makes the keys of the records that have none from their cells
	phaseWait    = "wait"    // a round of a run that may move records: the objects that have a record of the run to bind (identify_parents.go)
	phaseSlot    = "slot"    // a round: the keys whose parents are found
	phaseConnect = "connect" // a round: the joins of two things that are refused
	phaseKLabels = "klabels" // a round: the label of each key at a turn of the search for the groups
	phaseLabels  = "labels"  // a round: the groups of records that share a key
	phaseSettle  = "settle"  // a round: Go ends the search for the groups that its turns did not end
	phaseCopy    = "copy"    // a round: the labels of the groups that were whole go to the turn Go wrote
	phaseGroup   = "group"   // a round: the groups with their keys and records, and the questions about the keys that have a parent
	phaseAsk     = "ask"     // a round: the ids those keys make, from Go
	phaseRefs    = "refs"    // a round: the ids of those keys, and what the decisions say of the groups
	phaseCand    = "cand"    // a round: the objects each group could be (ADR-0266 decision 3)
	phaseRank    = "rank"    // a round: the groups are given their ids, one rank of candidates after another, over every group
	phaseFresh   = "fresh"   // a round: the groups that have no candidate are given the id of a key
	phaseDecide  = "decide"  // a round: the object of every group
	phaseMoved   = "moved"   // after a round that moved records of a parent: what stands under the parents it moved joins the run (identify_parents.go)
	phaseLookup  = "lookup"  // the records that only find an object
	phaseClaims  = "claims"  // the identifiers the objects are said to have
	phaseFinish  = "finish"  // what is left, the references and the objects of the run
	phaseDone    = "done"
)

// phaseSeedAll comes after phaseSeed in the identification of everything: every open record joins the records of the run (ADR-0130).
const phaseSeedAll = "seed_all"

// phasePlaces comes after the keys in a run that has decisions: the objects of the decisions are found (ADR-0266 decision 4, identify_places.go).
const phasePlaces = "places"

// phaseGone comes after the keys: what stands on the objects the records of the run moved away from joins the records of the run (ADR-0265, identify_gone.go).
const phaseGone = "gone"

// identState is the place of the identification and what it counts, kept under "identify" in the counts of the run.
type identState struct {
	// Full is the identification of everything (ingest.IdentifyStart.Full).
	Full bool `json:"full,omitempty"`
	// Recheck keeps the problems of the definitions Go made again of the records of the run's source (ingest.IdentifyStart.Recheck), and
	// Reread counts, by kind, the ones of records whose rows the run received (the receiving counted those already, ADR-0146).
	Recheck bool `json:"recheck,omitempty"`
	// Dormant are the references that wait for a source that is not collected and that this run cannot resolve (ingest.IdentifyStart.Dormant).
	Dormant []ingest.WaitingRef `json:"dormant,omitempty"`
	// DormantCounts is the records of the units done that those references are of, by the reference (ingest.WaitingRef.Key).
	DormantCounts map[string]int `json:"dormant_counts,omitempty"`
	// KeyLinks are the link definitions that find their end by a key of the To side (ingest.IdentifyStart.KeyLinks).
	KeyLinks []ingest.KeyLinks `json:"key_links,omitempty"`
	// Waiting are the references that wait for a source that is not collected (ingest.IdentifyStart.Waiting).
	Waiting []ingest.WaitingRef   `json:"waiting_refs,omitempty"`
	Reread  map[string]int        `json:"reread,omitempty"`
	Feeds   []ingest.IdentifyFeed `json:"feeds"`
	// KeptSources are the sources of Feeds whose plan was not given, and Kept counts the records of the run that take part with the copy of their keys (identify_kept.go).
	KeptSources []int64 `json:"kept_sources,omitempty"`
	Kept        int     `json:"kept,omitempty"`
	// Exceptions are the decisions of people about pairs of objects (ingest.IdentifyStart.Exceptions), the keys of their edges, and Decisions their rows.
	Exceptions []identException `json:"exceptions,omitempty"`
	Decisions  []identRow       `json:"decisions,omitempty"`
	// Told says the run keeps the results of the decisions of its KG (ingest.IdentifyStart.DecisionsKnown), read from the set DecisionSet: Due are the pairs whose
	// rows the KG was not computed under, Withdrawn the pairs no row decides any more, Stuck the pairs the KG last told as contradicted, and Against the pairs of the
	// decisions the data contradicts. Apart are the pairs of the decisions of different by their numbers (DecisionApart.Row).
	Told        bool        `json:"told,omitempty"`
	DecisionSet int64       `json:"decision_set,omitempty"`
	Due         [][2]string `json:"due,omitempty"`
	Withdrawn   [][2]string `json:"withdrawn,omitempty"`
	Against     [][2]string `json:"against,omitempty"`
	Stuck       [][2]string `json:"stuck,omitempty"`
	Apart       [][2]string `json:"apart,omitempty"`
	// NoPlace are the pairs of the rows with an object this KG has nothing of, Check the ones whose representative records give none of the keys of their object, and
	// Differs the values the two objects of a decision of same have differently before they are one (identify_report.go). PropertyNames names those values.
	NoPlace       [][2]string       `json:"no_place,omitempty"`
	Check         [][2]string       `json:"check,omitempty"`
	Differs       []identDiffer     `json:"differs,omitempty"`
	PropertyNames map[string]string `json:"property_names,omitempty"`
	// Places are the rows of calc_place (identify_places.go), and Rank the rank of candidates the round gives ids from.
	Places   int            `json:"places,omitempty"`
	Rank     int            `json:"rank,omitempty"`
	Schemes  map[string]int `json:"schemes"`
	Size     int            `json:"size"`
	Pages    int            `json:"pages"`
	Rounds   int            `json:"rounds"`
	Turns    int            `json:"turns"`
	Datasets []identDataset `json:"datasets"`
	Phase    string         `json:"phase"`
	// Cur and Cur2 and CurKey are the place in the range the phase goes through: the last record, page or group done.
	Cur    int64  `json:"cur"`
	Cur2   int64  `json:"cur2"`
	CurKey string `json:"cur_key"`
	MaxRid int64  `json:"max_rid"`
	Round  int    `json:"round"`
	Turn   int    `json:"turn"`
	// Relaxed says that the round takes the records that have a key whose parent is not found, with the keys they can give.
	Relaxed    bool `json:"relaxed"`
	RoundSlots int  `json:"round_slots"`
	Changed    int  `json:"changed"`
	Unsettled  bool `json:"unsettled"`
	// LeftRound is the first round that left some groups (0 when none has), so that the rounds after it leave the groups that share a
	// key with them (ADR-0116). It is set once, so every unit of a later round sees the same.
	LeftRound int `json:"left_round"`
	// Skipped says that Go did not end the search for the groups of the round because they were more than it holds.
	Skipped bool `json:"skipped"`
	AskLeft int  `json:"ask_left"`
	// Marked says that the marking of the objects the records moved away from is done, and Lost is how many there are (identify_gone.go).
	Marked bool `json:"marked,omitempty"`
	Lost   int  `json:"lost,omitempty"`
	// identParents is what the rounds keep of parents that move, and identUnclaimed of the claims of identifiers that the values that are nobody's take away.
	identParents
	identUnclaimed
	// Wide is the last record the records that share a key have been looked for from (identify_widen.go), and Widened how many were added.
	Wide    int64 `json:"wide,omitempty"`
	Widened int   `json:"widened,omitempty"`
	// Stored says whether the KG keeps anything a range could reach, and Measured that the marks of the range were measured (identify_scope.go).
	Stored   int                   `json:"stored,omitempty"`
	Measured bool                  `json:"measured,omitempty"`
	Counts   ingest.IdentifyCounts `json:"counts"`
}

type identDataset struct {
	DatasetNo int64 `json:"dataset_no"`
	Pages     int   `json:"pages"`
}

// need is what the unit the state is at waits for.
func (s *identState) need() ingest.IdentifyNeed {
	switch s.Phase {
	case phaseRebuild:
		return ingest.NeedRebuild
	case phaseAsk:
		return ingest.NeedAsk
	case phaseSettle:
		return ingest.NeedSettle
	}
	return ingest.NeedNothing
}

// identRun is what a unit works for.
type identRun struct {
	sp    pgschema.Space
	srcNo int64
	runNo int64
	st    *identState
	seen  identObserver
	// followed is Store.identFollowed.
	followed identFollowed
	// legacy reads every reference that is not solved (expHook.Legacy).
	legacy bool
}

// t is the name of a table of the KG of the run.
func (r *identRun) t(table string) string { return r.sp.Ref(table) }

// feedSQL are the literals of the feeds that the statements of the identification use: the feeds that make objects, and the order of
// the keys of the model, for the feeds of every source whose plan was given (a feed is by the source and its number).
func (r *identRun) feedSQL() string {
	var srcs, nos, creates, retires, names, ks, kf, ko, km []string
	var cs, cf, co, cb, cl, kg []string
	feeds := append([]ingest.IdentifyFeed(nil), r.st.Feeds...)
	sort.Slice(feeds, func(i, j int) bool {
		if feeds[i].SrcNo != feeds[j].SrcNo {
			return feeds[i].SrcNo < feeds[j].SrcNo
		}
		return feeds[i].Feed < feeds[j].Feed
	})
	for _, f := range feeds {
		srcs, nos, creates = append(srcs, strconv.FormatInt(f.SrcNo, 10)), append(nos, strconv.Itoa(f.Feed)), append(creates, strconv.FormatBool(f.Creates))
		names, retires = append(names, strconv.Itoa(f.NameCol)), append(retires, strconv.FormatBool(f.Retires))
		for _, k := range f.Keys {
			ks, kf = append(ks, strconv.FormatInt(f.SrcNo, 10)), append(kf, strconv.Itoa(f.Feed))
			ko, km, kg = append(ko, strconv.Itoa(k.Ord)), append(km, strconv.Itoa(k.ModelOrd)), append(kg, strconv.FormatBool(k.Strong))
			for i, label := range k.Contexts {
				cs, cf, co = append(cs, strconv.FormatInt(f.SrcNo, 10)), append(cf, strconv.Itoa(f.Feed)), append(co, strconv.Itoa(k.Ord))
				cb, cl = append(cb, strconv.Itoa(i+1)), append(cl, `"`+strings.NewReplacer(`\`, `\\`, `"`, `\"`, `'`, `''`).Replace(label)+`"`)
			}
		}
	}
	arr := func(items []string, typ string) string { return "'{" + strings.Join(items, ",") + "}'::" + typ + "[]" }
	return "feeds AS (SELECT src_no, feed_no, creates, name_col, retires FROM unnest(" + arr(srcs, "int") + ", " + arr(nos, "int") + ", " + arr(creates, "boolean") + ", " + arr(names, "int") +
		", " + arr(retires, "boolean") + ") AS f(src_no, feed_no, creates, name_col, retires)), " +
		"kord AS (SELECT src_no, feed_no, key_ord, model_ord, strong FROM unnest(" + arr(ks, "int") + ", " + arr(kf, "int") + ", " + arr(ko, "int") + ", " + arr(km, "int") + ", " + arr(kg, "boolean") +
		") AS k(src_no, feed_no, key_ord, model_ord, strong)), " +
		"kc AS (SELECT src_no, feed_no, key_ord, branch, label FROM unnest(" + arr(cs, "int") + ", " + arr(cf, "int") + ", " + arr(co, "int") + ", " + arr(cb, "int") + ", " + arr(cl, "text") +
		") AS c(src_no, feed_no, key_ord, branch, label))"
}

// dormantRef is the condition on a row of the references (the alias is given) that says the reference waits for a source that is not collected and that the
// run cannot resolve (ingest.IdentifyStart.Dormant): it is unresolved, of the identity of a feed or of an end of a link definition the run was told of. It is
// empty when the run was told of none.
func (r *identRun) dormantRef(alias string) string {
	if len(r.st.Dormant) == 0 {
		return ""
	}
	var srcs, defs, links []string
	for _, d := range r.st.Dormant {
		srcs, defs, links = append(srcs, strconv.FormatInt(d.SrcNo, 10)), append(defs, strconv.Itoa(d.Def)), append(links, strconv.FormatBool(d.Link))
	}
	a := alias + "."
	return "(" + a + "state = " + strconv.Itoa(int(pgschema.RefUnresolved)) + " AND EXISTS (SELECT 1 FROM unnest('{" + strings.Join(srcs, ",") + "}'::int[], '{" +
		strings.Join(defs, ",") + "}'::int[], '{" + strings.Join(links, ",") + "}'::boolean[]) AS d(src_no, def_no, link) WHERE d.src_no = " + a + "src_no AND d.def_no = " + a + "def_no AND " +
		"CASE WHEN d.link THEN " + a + "role IN (" + strconv.Itoa(int(pgschema.RefRoleLinkFrom)) + ", " + strconv.Itoa(int(pgschema.RefRoleLinkTo)) + ") ELSE " +
		a + "role = " + strconv.Itoa(int(pgschema.RefRoleIdentity)) + " END))"
}

// BeginIdentify starts the identification: see ingest.Identifier.
func (s *Store) BeginIdentify(ctx context.Context, lease ingest.RunLease, start ingest.IdentifyStart) error {
	if err := start.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		run, err := readRun(ctx, tx, lease, true)
		if err != nil {
			return err
		}
		sp, err := s.spaceOfRun(ctx, tx, run.kgID)
		if err != nil {
			return err
		}
		if err := ownsCalc(ctx, tx, sp, lease.No); err != nil {
			return err
		}
		if err := ownFeedGiven(ctx, tx, lease.No, run.srcNo, start.Feeds); err != nil {
			return err
		}
		if run.job == pgschema.CalcJobIdentify {
			return kernel.Errorf(ingest.CodeRunStage, "the identification of the run %d has begun already", lease.No)
		}
		var rd struct {
			RawDiff struct {
				Done bool `json:"done"`
			} `json:"raw_diff"`
			Receive struct {
				Datasets []struct {
					DatasetNo int64 `json:"dataset_no"`
					Pages     int   `json:"pages"`
				} `json:"datasets"`
			} `json:"receive"`
		}
		if err := json.Unmarshal(run.counts, &rd); err != nil {
			return kernel.Wrap(kernel.CodeInternal, err, "read the counts of the run")
		}
		if run.job != pgschema.CalcJobRawDiff || !rd.RawDiff.Done {
			return kernel.Errorf(ingest.CodeRunStage, "the comparison of the run %d is not done, so its records cannot be identified", lease.No)
		}
		st := identState{Full: start.Full, Recheck: start.Recheck, Dormant: start.Dormant, KeyLinks: start.KeyLinks, Waiting: start.Waiting, Feeds: start.Feeds, Exceptions: identExceptionsOf(start.Exceptions), Decisions: identRowsOf(start.Exceptions), PropertyNames: start.PropertyNames, Schemes: start.Schemes, Size: orInt(start.BucketRows, ingest.DefaultRawDiffBucketRows),
			Pages: orInt(start.Pages, ingest.DefaultIdentifyPages), Rounds: orInt(start.Rounds, ingest.DefaultIdentifyRounds),
			Turns: orInt(start.Turns, ingest.DefaultIdentifyTurns), Phase: phaseSeed, Round: 1}
		if err := st.readKG(ctx, tx, run.kgID, start); err != nil {
			return err
		}
		sort.Slice(rd.Receive.Datasets, func(i, j int) bool { return rd.Receive.Datasets[i].DatasetNo < rd.Receive.Datasets[j].DatasetNo })
		for _, d := range rd.Receive.Datasets {
			st.Datasets = append(st.Datasets, identDataset{DatasetNo: d.DatasetNo, Pages: d.Pages})
		}
		st.Cur, st.Cur2 = -1, -1
		return writeIdent(ctx, tx, lease, &st, true)
	})
}

// readKG reads what the place keeps of the KG: the pairs of the decisions whose computation is due, and the feeds of the sources whose plan is not given.
func (st *identState) readKG(ctx context.Context, tx *sql.Tx, kg string, start ingest.IdentifyStart) error {
	if err := st.askDue(ctx, tx, kg, start); err != nil {
		return err
	}
	return st.keptFeeds(ctx, tx, kg)
}

// askDue notes, for a run that is given the decisions, the pairs whose computation is due (identify_results.go).
func (st *identState) askDue(ctx context.Context, tx *sql.Tx, kg string, start ingest.IdentifyStart) error {
	if !start.DecisionsKnown {
		return nil
	}
	st.Told, st.DecisionSet = true, start.DecisionSet
	var err error
	st.Due, st.Withdrawn, st.Stuck, err = dueDecisions(ctx, tx, kg, start.DecisionSet, st.Decisions)
	return err
}

func orInt(v, def int) int {
	if v == 0 {
		return def
	}
	return v
}

// writeIdent writes the place to the run, moves the number of the units on and lets the lease run on. The attempt is the condition.
func writeIdent(ctx context.Context, tx *sql.Tx, l ingest.RunLease, st *identState, begin bool) error {
	text, err := json.Marshal(map[string]any{"identify": st})
	if err != nil {
		return kernel.Wrap(kernel.CodeInternal, err, "write the place of the identification")
	}
	set := pgschema.ColCalcPart + " = " + pgschema.ColCalcPart + " + 1"
	if begin {
		set = pgschema.ColCalcJob + " = " + strconv.Itoa(int(pgschema.CalcJobIdentify)) + ", " + pgschema.ColCalcPart + " = 0"
	}
	res, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+set+", "+pgschema.ColCounts+" = "+pgschema.ColCounts+" || $3::jsonb, "+
		pgschema.ColLeaseUntil+" = "+lease("$4")+", "+pgschema.ColUpdatedAt+" = now() WHERE "+guard()+" AND "+pgschema.ColStage+" = '"+
		string(ingest.RunComputing)+"'", l.No, l.Attempt, string(text), l.Term.Seconds())
	if err != nil {
		return dbErr(err, "write the place of the identification")
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return miss(ctx, tx, l)
	}
	return nil
}

// loadIdent reads the place of the run in the transaction and checks that the identification has begun.
func (s *Store) loadIdent(ctx context.Context, tx *sql.Tx, lease ingest.RunLease) (*identRun, error) {
	run, err := readRun(ctx, tx, lease, true)
	if err != nil {
		return nil, err
	}
	if run.job != pgschema.CalcJobIdentify {
		return nil, kernel.Errorf(ingest.CodeRunStage, "the identification of the run %d has not begun", lease.No)
	}
	st, err := identOf(run.counts)
	if err != nil {
		return nil, err
	}
	sp, err := s.spaceOfRun(ctx, tx, run.kgID)
	if err != nil {
		return nil, err
	}
	if err := ownsCalc(ctx, tx, sp, lease.No); err != nil {
		return nil, err
	}
	return &identRun{sp: sp, srcNo: run.srcNo, runNo: lease.No, st: &st, seen: s.identSeen, followed: s.identFollowed, legacy: s.expTest != nil && s.expTest.Legacy}, nil
}

// ownsCalc says that the tables of the computation are the run's: the comparison of the step before wrote its number there, and a
// run that is not that one (it went back to wait for a confirmation and another run took the tables, or the tables were emptied) must
// not read what is in them.
func ownsCalc(ctx context.Context, tx *sql.Tx, sp pgschema.Space, runNo int64) error {
	var owned bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+sp.Ref(pgschema.TableCalcOwner)+" WHERE "+pgschema.ColRunNo+" = $1)", runNo).Scan(&owned); err != nil {
		return dbErr(err, "read whose the tables of the computation are")
	}
	if !owned {
		return kernel.Errorf(ingest.CodeRunStage, "the tables of the computation are not the run %d's", runNo)
	}
	return nil
}

func identOf(counts []byte) (identState, error) {
	var in struct {
		Identify identState `json:"identify"`
	}
	if err := json.Unmarshal(counts, &in); err != nil {
		return identState{}, kernel.Wrap(kernel.CodeInternal, err, "read the place of the identification")
	}
	return in.Identify, nil
}

// IdentifyPlace says where the identification stands: see ingest.Identifier.
func (s *Store) IdentifyPlace(ctx context.Context, no int64) (ingest.IdentifyPlace, error) {
	var (
		place  ingest.IdentifyPlace
		stage  string
		job    int16
		counts []byte
	)
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT "+pgschema.ColStage+", "+pgschema.ColCalcJob+", "+pgschema.ColCounts+" FROM "+
			pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&stage, &job, &counts)
	})
	if isNoRows(err) {
		return place, kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	if err != nil {
		return place, dbErr(err, "read where the identification stands")
	}
	place.Stage = ingest.RunStage(stage)
	if job != pgschema.CalcJobIdentify {
		return place, nil
	}
	st, err := identOf(counts)
	if err != nil {
		return place, err
	}
	place.Begun, place.Finished = true, st.Phase == phaseDone
	place.Phase, place.Round, place.Turn, place.Need = st.Phase, st.Round, st.Turn, st.need()
	return place, nil
}

// IdentifyReport adds up what the identification did: see ingest.Identifier.
func (s *Store) IdentifyReport(ctx context.Context, no int64) (ingest.IdentifyCounts, error) {
	var counts []byte
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT "+pgschema.ColCounts+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&counts)
	})
	if isNoRows(err) {
		return ingest.IdentifyCounts{}, kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	if err != nil {
		return ingest.IdentifyCounts{}, dbErr(err, "read the counts of the identification")
	}
	st, err := identOf(counts)
	return st.Counts, err
}

// IdentifyStep does the unit the place says: see ingest.Identifier.
func (s *Store) IdentifyStep(ctx context.Context, lease ingest.RunLease) error {
	return s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		r, err := s.loadIdent(ctx, tx, lease)
		if err != nil {
			return err
		}
		if need := r.st.need(); need != ingest.NeedNothing || r.st.Phase == phaseDone {
			return kernel.Errorf(ingest.CodeRunStage, "the identification of the run %d is at %s, which is not a unit the database does alone", lease.No, r.st.Phase)
		}
		if err := r.unit(ctx, tx); err != nil {
			return fmt.Errorf("%s: %w", r.st.Phase, err)
		}
		return writeIdent(ctx, tx, lease, r.st, false)
	})
}

// unit does one unit of the phase the place is at and moves the place.
func (r *identRun) unit(ctx context.Context, tx *sql.Tx) error {
	units := map[string]func(context.Context, *sql.Tx) error{
		phaseSeed: r.seed, phaseSeedAll: r.seedAll, phaseKeys: r.copyKeys, phaseGone: r.gone, phaseWait: r.wait, phaseSlot: r.slot, phaseConnect: r.connect, phaseKLabels: r.keyLabels, phaseLabels: r.labels,
		phaseCopy: r.copyLabels, phasePlaces: r.places, phaseGroup: r.group, phaseRefs: r.refs, phaseCand: r.candidates, phaseRank: r.rank, phaseFresh: r.fresh,
		phaseDecide: r.decide, phaseMoved: r.moved, phaseLookup: r.lookup, phaseClaims: r.claims, phaseFinish: r.finish,
	}
	if unit, ok := units[r.st.Phase]; ok {
		return unit(ctx, tx)
	}
	return kernel.Errorf(kernel.CodeInternal, "the identification has no unit for %q", r.st.Phase)
}

// identObserver is a hook of the tests: it is told each statement of a unit, in the transaction of the unit, before it runs (the tests
// of the plans ask the server how it will run it). It belongs to a Store, so tests that run side by side do not meet; the code that
// runs leaves it nil.
type identObserver func(tx *sql.Tx, what, query string, args []any)

// saw tells the hook of the tests a statement.
func (r *identRun) saw(tx *sql.Tx, what, query string, args ...any) {
	if r.seen != nil {
		r.seen(tx, what, query, args)
	}
}

// exec runs a statement of a unit and says how many rows it changed.
func (r *identRun) exec(ctx context.Context, tx *sql.Tx, what, query string, args ...any) (int, error) {
	r.saw(tx, what, query, args...)
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, dbErr(err, what)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// scanTwo runs a statement that gives two numbers.
func (r *identRun) scanTwo(ctx context.Context, tx *sql.Tx, what, query string, args ...any) (int, int, error) {
	r.saw(tx, what, query, args...)
	var a, b sql.NullInt64
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&a, &b); err != nil {
		return 0, 0, dbErr(err, what)
	}
	return int(a.Int64), int(b.Int64), nil
}

// scanInt runs a statement that gives one number.
func (r *identRun) scanInt(ctx context.Context, tx *sql.Tx, what, query string, args ...any) (int64, error) {
	r.saw(tx, what, query, args...)
	var n sql.NullInt64
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		return 0, dbErr(err, what)
	}
	return n.Int64, nil
}
