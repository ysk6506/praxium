package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/kgread"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// The output of `praxium ingest run` (ADR-0139): for each run its report (ingest.RunReport, the fields of ADR-0129 under their names),
// the reasons of the safeguards, and the first problems the records of the source have, with their key and why. With -json the same is
// one JSON object a line.

// writeLine writes a line.
func writeLine(out io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(out, format+"\n", args...)
}

// cliShown is what is shown of a run.
type cliShown struct {
	no     int64
	source string
	kg     string
	// kgRef is the KG as an answer names it, the id and the alias, whatever the flag called it (the lines of text keep the name of the flag).
	kgRef    kgread.KGRef
	res      ingest.FlowResult
	problems []pgingest.RecordProblem
	total    int
	// falkor is how the copy of the KG into FalkorDB went after the run, when the command copies (ADR-0172).
	falkor *graph.ExportState
	// warnings are what the record of the run keeps of what went wrong after it ended (a copy into FalkorDB that failed, with its cause), the same as the REST answer reads.
	warnings []ingest.RunWarning
}

// endText is how a run came out: its end, or why it was left.
func (s cliShown) endText() string {
	if s.res.End.Stage != "" {
		text := string(s.res.End.Stage)
		if s.res.End.Code != "" {
			text += " code=" + s.res.End.Code
		}
		return text
	}
	return "left (" + s.res.Left + ")"
}

// printWaiting prints what waits for a source that is not collected yet (REQ-478): the counts, a note that says they are no problems, and for each source the
// rows wait for and why it is not collected (ADR-0218).
func printWaiting(out io.Writer, r ingest.RunReport) {
	printCounts(out, "waiting", r.Waiting)
	if len(r.WaitingSources) > 0 {
		writeLine(out, "  note: the waiting rows are not problems: they wait for the sources %s, which this KG has not collected yet (no run of them has been applied)", strings.Join(r.WaitingSources, ", "))
	}
	for _, w := range r.WaitingFor {
		writeLine(out, "  waiting source=%s reason=%s rows=%d", w.Source, w.Reason, w.Count)
	}
}

// printUpgrade tells what a run did when it was the first computation of an upgraded KG.
func printUpgrade(out io.Writer, u *ingest.SettleUpgrade) {
	if u != nil {
		writeLine(out, "  upgrade objects_merged=%d objects_split=%d children_merged=%d", u.Merged, u.Split, u.Children)
	}
}

// printRun prints a run for a person.
func printRun(out io.Writer, s cliShown) {
	r := s.res.Report
	writeLine(out, "ingest run=%s source=%s kg=%s end=%s at=%s", kernel.RunRef(s.no), s.source, s.kg, s.endText(), r.At)
	if s.res.End.Stage == "" {
		return
	}
	outcome := s.outcomeOf()
	printCause(out, outcome)
	for _, d := range r.Datasets {
		post := ""
		if d.PostRead {
			post = " read_with=POST" // REQ-411: a dataset that is read with POST says so, as a POST is not tried again
		}
		writeLine(out, "  dataset %s coverage=%s pages=%d records=%d unreadable=%d skipped=%d added=%d modified=%d unchanged=%d deleted=%d unseen=%d returned=%d duplicates=%d released=%d%s",
			d.Dataset, d.Coverage, d.Pages, d.Records, d.Unreadable, d.Skipped, d.Added, d.Modified, d.Unchanged, d.Deleted, d.Unseen, d.Returned, d.Duplicates, d.Released, post)
	}
	printUnreadable(out, outcome)
	i := r.Identify
	writeLine(out, "  identify bound=%d new_objects=%d new_keys=%d dropped=%d unresolved=%d lost_claims=%d left=%d unsettled=%d",
		i.Bound, i.NewObjects, i.NewKeys, i.Dropped, i.Unresolved, i.LostClaims, i.Left, i.Unsettled)
	writeLine(out, "  expand everything=%d old_objects=%d expand_retiring_new=%d", r.Expand.Everything, r.Expand.OldObjects, r.Expand.RetiringNew)
	o := r.Recompute
	writeLine(out, "  recompute objects=%d recompute_retiring_all=%d empty=%d left=%d too_many=%d unreadable=%d isolated=%d multi_source_attributes=%d decided_by_source_id=%d",
		o.Objects, o.RetiringAll, o.Empty, o.Left, o.TooMany, o.Unreadable, o.Isolated, o.MultiSource, o.BySourceID)
	printUpgrade(out, s.res.Upgrade)
	writeLine(out, "  links links=%d missing=%d ambiguous=%d conflicts=%d lost=%d", r.Links.Links, r.Links.Missing, r.Links.Ambiguous, r.Links.Conflicts, r.Links.Lost)
	writeLine(out, "  isolate idents=%d missing=%d retiring=%d cardinality=%d", r.Isolate.Idents, r.Isolate.Missing, r.Isolate.Retiring, r.Isolate.Cardinality)
	writeLine(out, "  diff rows=%d chunks=%d fingerprint=%s retired_objects=%d", r.Diff.Rows, r.Diff.Chunks, r.Diff.Fingerprint, r.Diff.RetiredObjects)
	for _, x := range r.Diff.Tally {
		writeLine(out, "  diff %s %s %s=%d", x.Kind, x.Type, x.Change, x.Rows)
	}
	if len(s.res.Times) > 0 {
		line := "  time"
		for _, t := range s.res.Times {
			line += fmt.Sprintf(" %s=%dms", t.Step, t.Millis)
		}
		writeLine(out, "%s", line)
	}
	for _, p := range r.Problems {
		writeLine(out, "  problems %s=%d", p.Code, p.Count)
		if p.Code == ingest.ProblemExtraColumn {
			// the columns no dataset column reads are counted, not listed below, so that they do not push the problems of the data out
			writeLine(out, "  note: %d undeclared_column problems are counted and not listed: columns of the file that no dataset column reads; "+
				"ignore_undeclared_columns on the dataset leaves them all out", p.Count)
		}
	}
	printCounts(out, "warning", r.Warnings)
	printCounts(out, "notice", r.Notices)
	printWaiting(out, r)
	for _, g := range s.res.Guard {
		writeLine(out, "  guard %s stop=%t%s", g.Code, g.Stop, guardNumbers(g))
		if !g.Stop {
			writeLine(out, "  note: %s did not stop the run: %s", g.Code, guardWent(g.Code))
		}
	}
	printProblems(out, s.problems, s.total)
	if s.falkor != nil {
		writeLine(out, "  %s", falkorsink.Line(*s.falkor))
	}
}

// printCounts prints one line for each count of a report, headed by its kind.
func printCounts(out io.Writer, kind string, counts []ingest.ReportCount) {
	for _, c := range counts {
		writeLine(out, "  %s %s=%d", kind, c.Code, c.Count)
	}
}

// printProblems prints the first problems of the source, and how many more there are.
func printProblems(out io.Writer, list []pgingest.RecordProblem, total int) {
	for _, p := range list {
		field := ""
		if p.Field != "" {
			field = " field=" + p.Field
		}
		writeLine(out, "  problem %s dataset=%s key=%s%s: %s", p.Kind, p.Dataset, p.Key, field, p.Reason)
	}
	if more := total - len(list); more > 0 {
		writeLine(out, "  ... %d more problems the records of the source have (%d in all)", more, total)
	}
}

// guardReasons reads the reasons of the safeguards a run's end keeps (ingest.VerdictText).
func guardReasons(verdict string) []ingest.GuardReason {
	var out []ingest.GuardReason
	if verdict != "" && json.Unmarshal([]byte(verdict), &out) != nil {
		return nil
	}
	return out
}

// guardNumbers is the numbers of a reason that has them.
func guardNumbers(g ingest.GuardReason) string {
	switch g.Code {
	case ingest.GuardMassLoss:
		return fmt.Sprintf(" type=%s closed=%d live=%d", g.Type, g.Closed, g.Live)
	case ingest.GuardIncomplete:
		return fmt.Sprintf(" datasets=%d left_out=%d seen_only=%d", g.Datasets, g.LeftOut, g.SeenOnly)
	case ingest.GuardStageLimit:
		return fmt.Sprintf(" bytes=%d limit=%d", g.Bytes, g.Limit)
	}
	return ""
}

// guardWent says what a reason of the safeguards that did not stop a run did to it (ADR-0154): the run computed everything, or applied with
// what the reason is about.
func guardWent(code string) string {
	switch code {
	case ingest.GuardRulesChanged:
		return "the rules for choosing between the values of the sources are not the ones the source applied last by (the definitions did not change), so it computed the whole KG again"
	case ingest.GuardDefinitionsChanged:
		return "the definitions changed since the source applied last, so it computed the whole KG again"
	case ingest.GuardFirstApply:
		return "the source applied no definitions before, so it computed the whole KG"
	case ingest.GuardIncomplete:
		return "the datasets that were not read whole kept their records as they were"
	case ingest.GuardMassLoss:
		return "it was let apply (-accept mass_loss) and closed the objects counted"
	}
	return "it went on with it"
}

// stoppedBy is the codes of the reasons that stopped a run, each once.
func stoppedBy(verdict string) []string {
	var out []string
	seen := map[string]bool{}
	for _, g := range guardReasons(verdict) {
		if g.Stop && !seen[g.Code] {
			seen[g.Code] = true
			out = append(out, g.Code)
		}
	}
	return out
}

// cliJSONProblem is a problem of the source as -json gives it.
type cliJSONProblem struct {
	Kind    string `json:"kind"`
	Dataset string `json:"dataset"`
	Key     string `json:"key"`
	Field   string `json:"field,omitempty"`
	Reason  string `json:"reason"`
}

// printRunJSON prints a run as one JSON object.
func printRunJSON(out io.Writer, s cliShown) {
	problems := []cliJSONProblem{}
	for _, p := range s.problems {
		problems = append(problems, cliJSONProblem{Kind: p.Kind, Dataset: p.Dataset, Key: p.Key, Field: p.Field, Reason: p.Reason})
	}
	guard := s.res.Guard
	if guard == nil {
		guard = []ingest.GuardReason{}
	}
	times := s.res.Times
	if times == nil {
		times = []ingest.ReportTime{}
	}
	outcome := s.outcomeOf()
	text, _ := json.Marshal(struct {
		Run           string                  `json:"run"`
		Source        string                  `json:"source"`
		KG            string                  `json:"kg"`
		KGAlias       any                     `json:"kg_alias"`
		Stage         string                  `json:"stage,omitempty"`
		Code          string                  `json:"code,omitempty"`
		Reason        string                  `json:"reason,omitempty"`
		End           *ingest.OutcomeEnd      `json:"end"`
		Warnings      []ingest.OutcomeWarning `json:"warnings"`
		Left          string                  `json:"left,omitempty"`
		Report        ingest.RunReport        `json:"report"`
		Times         []ingest.ReportTime     `json:"times"`
		Guard         []ingest.GuardReason    `json:"guard"`
		Problems      []cliJSONProblem        `json:"problems"`
		ProblemsTotal int                     `json:"problems_total"`
		FalkorDB      *cliJSONFalkor          `json:"falkordb,omitempty"`
	}{Run: kernel.RunRef(s.no), Source: s.source, KG: s.jsonKG(), KGAlias: s.kgRef.AliasValue(), Stage: string(s.res.End.Stage), Code: s.res.End.Code, Reason: s.res.End.Reason, End: outcome.End, Warnings: outcome.Warnings, Left: s.res.Left,
		Report: s.res.Report, Times: times, Guard: guard, Problems: problems, ProblemsTotal: s.total, FalkorDB: jsonFalkor(s.falkor)})
	writeLine(out, "%s", text)
}

// jsonKG is the KG of the JSON answer: its id, as the REST answers give it; the name the flag used when the KG cannot be found.
func (s cliShown) jsonKG() string {
	if s.kgRef.ID != "" {
		return s.kgRef.ID
	}
	return s.kg
}

// cliJSONFalkor is the copy into FalkorDB as -json gives it.
type cliJSONFalkor struct {
	OK            bool   `json:"ok"`
	Code          string `json:"code,omitempty"`
	Graph         string `json:"graph"`
	Whole         bool   `json:"whole"`
	Nodes         int64  `json:"nodes"`
	Relationships int64  `json:"relationships"`
	Removed       int64  `json:"removed"`
}

func jsonFalkor(s *graph.ExportState) *cliJSONFalkor {
	if s == nil {
		return nil
	}
	return &cliJSONFalkor{OK: s.OK, Code: s.Code, Graph: s.Graph, Whole: s.Full, Nodes: s.Nodes, Relationships: s.Relations, Removed: s.Removed}
}

// printEnd is the last lines of the runs: the verdict, and where the result is.
func printEnd(out io.Writer, problems int, f ingestFlags) {
	switch problems {
	case 0:
		writeLine(out, "completed without problems")
	case 1:
		writeLine(out, "completed with 1 problem (see \"problem\" lines above)")
	default:
		writeLine(out, "completed with %d problems (see \"problem\" lines above)", problems)
	}
	writeLine(out, "The result is in the KG %s of the PostgreSQL database. Look at it with: praxium local -store-dsn-file %s", f.kg, f.dsnFile)
}

// stageLimitStopped says whether the stage limit is one of the reasons that stopped a run.
func stageLimitStopped(verdict string) bool {
	return slices.Contains(stoppedBy(verdict), ingest.GuardStageLimit)
}

// stageLimitError says what to do about a run that the stage limit stopped: more -accept does not help, the limit does.
func stageLimitError(no int64) error {
	return kernel.Errorf(ingest.CodeGuardStop, "the run %s was stopped while it received the source, before it applied anything: it would have staged more bytes than "+
		"limits.max_stage_bytes of the source definition allows (the guard line above has the numbers); raise that limit, or make the source give less, and run again", kernel.RunRef(no))
}
