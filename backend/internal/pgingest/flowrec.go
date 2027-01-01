package pgingest

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// What the runner of the new flow writes and reads of a run itself (ingest.RunKeeper and ingest.RunTotalsReader, ADR-0129): the time of the
// run, the problems the computation wrote by kind, the end of a run that does not go on with its staged tables emptied, and what the record
// of the run counts of its steps.

var (
	_ ingest.FlowStore       = (*Store)(nil)
	_ ingest.RunTotalsReader = (*Store)(nil)
	_ ingest.GuardKeeper     = (*Store)(nil)
	_ ingest.TimeKeeper      = (*Store)(nil)
)

// KeepTime adds the milliseconds a step of a run took to its time under "time" in the counts of the run: see ingest.TimeKeeper. It is
// written also when the run is over, since the last step (the cleaning) ends the run before its time is known.
func (s *Store) KeepTime(ctx context.Context, l ingest.RunLease, step string, millis int64) error {
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		c := pgschema.ColCounts
		res, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+c+" = "+c+" || jsonb_build_object('time', COALESCE("+c+" -> 'time', '{}'::jsonb) || "+
			"jsonb_build_object($3::text, COALESCE(("+c+" -> 'time' ->> $3::text)::bigint, 0) + $4::bigint)) WHERE "+pgschema.ColRunNo+" = $1 AND "+pgschema.ColAttempt+" = $2",
			l.No, l.Attempt, step, millis)
		if err != nil {
			return dbErr(err, "keep the time of a step of the run")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return miss(ctx, tx, l)
		}
		return nil
	})
}

// KeepGuard keeps the reasons of the safeguards of a run they let go on, under "guard" in its counts, where the end of a run they stopped
// keeps them too: see ingest.GuardKeeper. The run is computing (the safeguards judge it before its apply) and the write lets its lease run
// on; written again by a server that takes the run over, it holds the same reasons.
func (s *Store) KeepGuard(ctx context.Context, l ingest.RunLease, verdict string) error {
	if !json.Valid([]byte(verdict)) {
		return kernel.Errorf(kernel.CodeInvalidValue, "the reasons of the safeguards are kept as JSON (ingest.VerdictText)")
	}
	return s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColCounts+" = "+pgschema.ColCounts+" || jsonb_build_object('guard', $3::jsonb), "+
			pgschema.ColLeaseUntil+" = "+lease("$4")+", "+pgschema.ColUpdatedAt+" = now() WHERE "+guard()+" AND "+pgschema.ColStage+" = '"+string(ingest.RunComputing)+"'",
			l.No, l.Attempt, verdict, l.Term.Seconds())
		if err != nil {
			return dbErr(err, "keep the reasons of the safeguards")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return miss(ctx, tx, l)
		}
		return nil
	})
}

// FixRunTime writes the time of the run under "run" in its counts when it has none, and gives the time it has: see ingest.RunKeeper.
func (s *Store) FixRunTime(ctx context.Context, l ingest.RunLease, at time.Time) (time.Time, error) {
	var text string
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColCounts+" = CASE WHEN "+pgschema.ColCounts+" ? 'run' THEN "+
			pgschema.ColCounts+" ELSE "+pgschema.ColCounts+" || jsonb_build_object('run', jsonb_build_object('at', $3::text)) END, "+pgschema.ColLeaseUntil+" = "+
			lease("$4")+", "+pgschema.ColUpdatedAt+" = now() WHERE "+guard()+" RETURNING "+pgschema.ColCounts+" #>> '{run,at}'",
			l.No, l.Attempt, at.UTC().Format(time.RFC3339Nano), l.Term.Seconds()).Scan(&text)
		if isNoRows(err) {
			return miss(ctx, tx, l)
		}
		return dbErr(err, "write the time of the run")
	})
	if err != nil {
		return time.Time{}, err
	}
	return parseRunTime(text)
}

func parseRunTime(text string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, kernel.Errorf(kernel.CodeInternal, "the time of a run is not one this unit wrote")
	}
	return t.UTC(), nil
}

// TallyProblems counts the problems the computation of the run wrote, by kind, and keeps them under "problems" in its counts: see
// ingest.RunKeeper. The difference of the run must be done and the tables of the computation the run's.
func (s *Store) TallyProblems(ctx context.Context, l ingest.RunLease) (map[string]int, error) {
	var text []byte
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		r, err := s.mustDiff(ctx, tx, l, true)
		if err != nil {
			return err
		}
		if !r.st.Finished {
			return kernel.Errorf(ingest.CodeRunStage, "the difference of the run %d is not done, so its problems are not counted", l.No)
		}
		// one statement counts and keeps: the table has a line for each problem of the records of the run (I4: it is read once, by kind). The
		// problems of the definitions made again of records whose rows the run received are left out: the receiving counted them (ADR-0146)
		// The problems are split by the source of the record they are of (REQ-480): the run's own are the ones of the datasets it collected, and the ones
		// that its computation newly gave records of other sources (the objects those read, the links that end in them) are counted apart.
		calc, rec := r.sp.Ref(pgschema.TableCalcProblem), r.sp.Ref(pgschema.TableCalcRecord)
		// the problems that the records the identification left out keep are counted with them: they are not made again, and are as they were (ADR-0234)
		var idText []byte
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE("+pgschema.ColCounts+" -> 'identify', '{}'::jsonb) FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", l.No).Scan(&idText); err != nil {
			return dbErr(err, "read the place of the identification")
		}
		ident := &identRun{sp: r.sp, st: &identState{}}
		if err := json.Unmarshal(idText, ident.st); err != nil {
			return kernel.Wrap(kernel.CodeInternal, err, "read the place of the identification")
		}
		own := "(SELECT COALESCE(jsonb_object_agg(k, n), '{}'::jsonb) FROM (SELECT k, sum(n) AS n FROM (SELECT k, n FROM (SELECT p." + pgschema.ColKind + " AS k, count(*) - COALESCE((" + pgschema.TableSyncRun + "." +
			pgschema.ColCounts + " #>> ARRAY['identify', 'reread', p." + pgschema.ColKind + "])::int, 0) AS n FROM " + calc + " p JOIN " + rec +
			" c ON c.rid = p.rid WHERE c." + pgschema.ColSrcNo + " = " + pgschema.TableSyncRun + "." + pgschema.ColSrcNo + " GROUP BY 1) x WHERE n > 0" + ident.skippedProblems(true) + ") u GROUP BY k) z)"
		other := "(SELECT COALESCE(jsonb_object_agg(k, n), '{}'::jsonb) FROM (SELECT k, sum(n) AS n FROM (SELECT p." + pgschema.ColKind + " AS k, count(*) AS n FROM " + calc + " p JOIN " + rec +
			" c ON c.rid = p.rid WHERE c." + pgschema.ColSrcNo + " <> " + pgschema.TableSyncRun + "." + pgschema.ColSrcNo + " GROUP BY 1" + ident.skippedProblems(false) + ") u GROUP BY k) y)"
		err = tx.QueryRowContext(ctx, "UPDATE "+pgschema.TableSyncRun+" SET "+pgschema.ColCounts+" = "+pgschema.ColCounts+" || jsonb_build_object('problems', "+own+
			", 'problems_other', "+other+"), "+pgschema.ColLeaseUntil+" = "+lease("$3")+", "+pgschema.ColUpdatedAt+
			" = now() WHERE "+guard()+" RETURNING "+pgschema.ColCounts+" -> 'problems'", l.No, l.Attempt, l.Term.Seconds()).Scan(&text)
		return dbErr(err, "count the problems of the run")
	})
	if err != nil {
		return nil, err
	}
	out := map[string]int{}
	if err := json.Unmarshal(text, &out); err != nil {
		return nil, kernel.Wrap(kernel.CodeInternal, err, "read the problems of the run")
	}
	return out, nil
}

// EndRunEmptied ends a run that does not go on, with its staged tables emptied: see ingest.RunKeeper. The receiving partition of its
// source is emptied, and the tables of the computation when they are the run's (another run's are left as they are).
func (s *Store) EndRunEmptied(ctx context.Context, l ingest.RunLease, end ingest.RunEnd) error {
	if err := end.Validate(); err != nil {
		return err
	}
	return s.tx(ctx, roleBulk, func(tx *sql.Tx) error {
		var kgID, stage string
		var srcNo, attempt int64
		err := tx.QueryRowContext(ctx, "SELECT "+pgschema.ColKGID+", "+pgschema.ColSrcNo+", "+pgschema.ColAttempt+", "+pgschema.ColStage+" FROM "+pgschema.TableSyncRun+
			" WHERE "+pgschema.ColRunNo+" = $1 FOR UPDATE", l.No).Scan(&kgID, &srcNo, &attempt, &stage)
		if err != nil || attempt != l.Attempt || ingest.RunStage(stage).Over() {
			if err != nil && !isNoRows(err) {
				return dbErr(err, "read the run")
			}
			return miss(ctx, tx, l)
		}
		if err := s.emptyStaged(ctx, tx, kgID, srcNo, l.No); err != nil {
			return err
		}
		if end.Full {
			// a run discarded after its apply (ADR-0130): its source is received whole, and its KG computed whole, by the next run
			if _, err := tx.ExecContext(ctx, "UPDATE "+pgschema.TableSourceState+" AS s SET full_receive = true, full_compute = true WHERE s."+pgschema.ColSrcNo+" = $1", srcNo); err != nil {
				return dbErr(err, "mark the source of the run that is discarded")
			}
		}
		return endIn(ctx, tx, l, end)
	})
}

// emptyStaged empties the receiving partition of the source of a run and, when they are the run's, the tables of the computation.
func (s *Store) emptyStaged(ctx context.Context, tx *sql.Tx, kgID string, srcNo, runNo int64) error {
	sp, err := s.spaceOfRun(ctx, tx, kgID)
	if err != nil {
		return err
	}
	var owns bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+sp.Ref(pgschema.TableCalcOwner)+" WHERE "+pgschema.ColRunNo+" = $1)", runNo).Scan(&owns); err != nil {
		return dbErr(err, "read whose the tables of the computation are")
	}
	statements := []func() (string, error){func() (string, error) { return sp.TruncateReceiveSQL(srcNo) }}
	if owns {
		statements = append(statements, sp.TruncateComputeSQL)
	}
	for _, stmt := range statements {
		q, err := stmt()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return dbErr(err, "empty the staged tables of the run")
		}
	}
	return nil
}

// runTotalsCounts is what the totals read of the counts of a run: the state every step keeps there.
type runTotalsCounts struct {
	EndCause    string `json:"end_cause"`
	ApplyReason string `json:"apply_reason"`
	TriggerRef  string `json:"trigger_ref"`
	// Warnings is what was told of the run after it ended (AddRunWarning).
	Warnings []ingest.RunWarning `json:"outcome_warnings"`
	Run      struct {
		At string `json:"at"`
	} `json:"run"`
	Receive struct {
		Datasets       []datasetCount `json:"datasets"`
		SourceRevision string         `json:"source_revision"`
	} `json:"receive"`
	RawDiff   rawDiffState   `json:"raw_diff"`
	Identify  identState     `json:"identify"`
	Expand    expState       `json:"expand"`
	Recompute rcpState       `json:"recompute"`
	Links     rclState       `json:"recompute_links"`
	Isolate   isoState       `json:"isolate"`
	Diff      *diffState     `json:"diff"`
	Problems  map[string]int `json:"problems"`
	// ProblemsOther is the problems of the records of other sources that the computation of the run gave (REQ-480).
	ProblemsOther map[string]int `json:"problems_other"`
	// Waiting is what the run set aside for a source that is not collected yet (REQ-478), by kind.
	Waiting map[string]int `json:"waiting"`
	// WaitingRefs is the same rows by the reference they are of (ingest.WaitingRef.Key).
	WaitingRefs map[string]int   `json:"waiting_refs"`
	Guard       json.RawMessage  `json:"guard"`
	Time        map[string]int64 `json:"time"`
	Review      *reviewCounts    `json:"review"`
	Settle      *struct {
		Counts ingest.SettleCounts `json:"counts"`
	} `json:"settle"`
	// Stream is there for a run that is the open run of a stream closed (streamwindow.go): the reports of its chunks added up.
	Stream *struct {
		Report *ingest.RunReport `json:"report"`
	} `json:"stream"`
}

// RunTotals reads what the record of a run counts of its steps: see ingest.RunTotalsReader.
func (s *Store) RunTotals(ctx context.Context, no int64) (ingest.RunTotals, error) {
	var counts []byte
	err := s.tx(ctx, roleApplier, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT "+pgschema.ColCounts+" FROM "+pgschema.TableSyncRun+" WHERE "+pgschema.ColRunNo+" = $1", no).Scan(&counts)
	})
	if isNoRows(err) {
		return ingest.RunTotals{}, kernel.Errorf(kernel.CodeNotFound, "no run %d", no)
	}
	if err != nil {
		return ingest.RunTotals{}, dbErr(err, "read the counts of the run")
	}
	return totalsOf(counts)
}

// totalsOf is what the counts of a run say of its steps.
func totalsOf(counts []byte) (ingest.RunTotals, error) {
	var in runTotalsCounts
	err := json.Unmarshal(counts, &in)
	if err != nil {
		return ingest.RunTotals{}, kernel.Wrap(kernel.CodeInternal, err, "read the counts of the run")
	}
	out := ingest.RunTotals{Identify: in.Identify.Counts, Expand: in.Expand.Counts, Recompute: in.Recompute.Counts, Links: in.Links.Counts,
		Isolate: in.Isolate.Counts, Problems: in.Problems, OtherProblems: in.ProblemsOther, Waiting: in.Waiting, WaitingRefs: in.WaitingRefs, Dormant: in.Identify.DormantCounts, Times: in.Time, RawDiff: ingest.RawDiffReport{Counts: in.RawDiff.Totals}, Guard: ingest.GuardReasonsOf(in.Guard), SourceRevision: in.Receive.SourceRevision, EndCause: in.EndCause, ApplyReason: in.ApplyReason, TriggerRef: in.TriggerRef, Warnings: in.Warnings}
	if in.Review != nil {
		out.Review = in.Review.state()
	}
	if in.Settle != nil {
		out.Upgrade = in.Settle.Counts.Upgrade
	}
	if in.Stream != nil {
		out.Window = in.Stream.Report
	}
	if in.Run.At != "" {
		if out.At, err = parseRunTime(in.Run.At); err != nil {
			return out, err
		}
	}
	for _, d := range in.RawDiff.Datasets {
		out.RawDiff.Datasets = append(out.RawDiff.Datasets, d.cover())
	}
	out.Receive = in.receivedOf()
	if in.Diff != nil && in.Diff.Finished {
		if out.Diff, err = in.Diff.report(); err != nil {
			return out, err
		}
	}
	return out, nil
}

// receivedOf is what the counts of a run say of the datasets it received, with the fates its settling counted for them.
func (in *runTotalsCounts) receivedOf() []ingest.ReceivedDataset {
	var out []ingest.ReceivedDataset
	for _, d := range in.Receive.Datasets {
		skipped := 0
		for _, n := range d.Skipped {
			skipped += n
		}
		line := ingest.ReceivedDataset{Dataset: d.Dataset, Pages: d.Pages, Records: d.Records, Unreadable: d.Unreadable, Skipped: skipped,
			Coverage: d.Coverage, Read: d.Read, PostRead: d.PostRead, Problems: d.Problems, Derive: d.Derive, Samples: d.Samples, NotSent: d.NotSent, RateReduced: d.RateReduced}
		if in.Settle != nil {
			for _, f := range in.Settle.Counts.Fates {
				if f.DatasetNo == d.DatasetNo {
					f := f
					line.Fates = &f
				}
			}
		}
		out = append(out, line)
	}
	return out
}
