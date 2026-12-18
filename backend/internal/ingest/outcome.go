package ingest

import (
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The outcome of a run: how it ended, why, the lines of its datasets that could not be read, and the warnings that came after it (ADR-0250). One value
// made in one place, which the REST answer, the command line (its text and its -json), the trial ingest and the screens all give as it is. The part that
// decides who may read the words of a cause (Shown) is made here once, and the readers do not make their own.

// The codes of the warnings of an outcome. A warning is something that went wrong after the run ended and did not change how it ended.
const (
	// WarnGraphCopy is the copy of the KG into FalkorDB that failed after a run that succeeded: the KG is applied and the next run catches the graph up.
	WarnGraphCopy = "graph_copy_failed"
	// WarnNotSent is a dataset read through steps that took values of the steps before and could not send some of them in a request (a value with a slash for a
	// path, an encoded separator, a transform that gave nothing): the dataset is not what the source has, and the words say how many and why (ADR-0251).
	WarnNotSent = "values_not_sent"
	// WarnRateReduced is a dataset whose read the source slowed down by answering 429 or 503, so that the rest of the read went slower. The dataset is read
	// whole: the warning says why the run took the time it took, with the status, how many answers, how long the read waited and the rate before and after (ADR-0261).
	WarnRateReduced = "rate_reduced"
)

// OutcomeCause is the cause of a failure as the contract says it: Code is the code of the end (a screen translates it), Text the words (nil when the caller
// may not read them) and Shown whether the caller reads them, so that a cause that is not there and a cause that is not shown are told apart (ADR-0238).
type OutcomeCause struct {
	Code  *string `json:"code"`
	Text  *string `json:"text"`
	Shown bool    `json:"shown"`
}

// NewOutcomeCause is the cause of a code and a text taken out of the secrets (CauseText, CleanCause). Hidden says that there is a text the caller may not read.
// It gives nil for no cause: no text and nothing hidden.
func NewOutcomeCause(code, text string, hidden bool) *OutcomeCause {
	switch {
	case text != "":
		return &OutcomeCause{Code: textPtr(code), Text: &text, Shown: true}
	case hidden:
		return &OutcomeCause{Code: textPtr(code)}
	}
	return nil
}

func textPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// OutcomeEnd is how a run that is over ended: the class for a failure, the code, the fixed reason every reader may see, and the cause.
type OutcomeEnd struct {
	Class  *string       `json:"class"`
	Code   *string       `json:"code"`
	Reason *string       `json:"reason"`
	Cause  *OutcomeCause `json:"cause"`
}

// OutcomeWarning is something that went wrong or was left out without changing how the run ended, with its cause. Dataset names the dataset it is about, and is
// nil for a warning about the run as a whole (the copy into FalkorDB). This is the place for every reason that is told of one dataset and does not end the run:
// a producer adds a warning with its own code and the dataset (DatasetWarning) to the input of OutcomeOf, and every reader gives it as it gives the others.
type OutcomeWarning struct {
	Code    string        `json:"code"`
	Dataset *string       `json:"dataset"`
	Cause   *OutcomeCause `json:"cause"`
}

// OutcomeDataset is what is told of the lines of a dataset that could not be read: how many (Unreadable) and the first ones (Samples, at most MaxLineSamples).
type OutcomeDataset struct {
	Dataset    string       `json:"dataset"`
	Unreadable int          `json:"unreadable"`
	Samples    *LineSamples `json:"samples"`
}

// RunOutcome is the outcome of a run. End is nil while the run is not over (and for a run that was left where it is). Datasets are the datasets that had
// lines that could not be read; their samples are also in the report, so the JSON of an outcome leaves them out.
type RunOutcome struct {
	End      *OutcomeEnd      `json:"end"`
	Datasets []OutcomeDataset `json:"-"`
	Warnings []OutcomeWarning `json:"warnings"`
	// Waiting is the other run of the KG this run waits for, with why (ADR-0260); nil when it waits for none.
	Waiting *OutcomeWaiting `json:"waiting_for"`
}

// OutcomeWaiting is the run a run waits for (its id, R-000007), why, and what a person does about it in words.
type OutcomeWaiting struct {
	RunID   string `json:"run_id"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// WaitingOf is the other run of the KG a run waits for as every reader gives it, or nil.
func WaitingOf(w *RunWait) *OutcomeWaiting {
	if w == nil || w.Run <= 0 {
		return nil
	}
	ref := kernel.RunRef(w.Run)
	if w.Reason == WaitOlderDefinitions {
		return &OutcomeWaiting{RunID: ref, Reason: w.Reason, Message: "the run " + ref + " of this KG reads by older definitions and is not over: it goes first. Wait until it ends, or discard or cancel it."}
	}
	return &OutcomeWaiting{RunID: ref, Reason: WaitKGBusy, Message: "the run " + ref + " of this KG is at work: one run of a KG works at a time. Wait until it ends, or cancel it."}
}

// OutcomeInput is what an outcome is made of: whether the run is over and how it ended (the words of the cause, which the readers who may not read are
// not given and Hidden says there were some), the report with the lines of its datasets, and the warnings.
type OutcomeInput struct {
	Over        bool
	Class, Code string
	Reason      string
	Cause       string
	CauseHidden bool
	Report      RunReport
	Warnings    []OutcomeWarning
	// Waiting is the run this run waits for (ADR-0260); nil for none.
	Waiting *RunWait
}

// OutcomeOf makes the outcome of a run. The cause is taken out of the shapes of a secret once more, so that a caller who gives a text that was not made by
// CauseText still gives none that holds one.
func OutcomeOf(in OutcomeInput) RunOutcome {
	out := RunOutcome{Warnings: append([]OutcomeWarning{}, in.Warnings...), Waiting: WaitingOf(in.Waiting)}
	for _, d := range in.Report.Datasets {
		if w, ok := NotSentWarning(d.Dataset, d.NotSent); ok {
			out.Warnings = append(out.Warnings, w)
		}
	}
	for _, d := range in.Report.Datasets {
		if w, ok := RateReducedWarning(d.Dataset, d.RateReduced); ok {
			out.Warnings = append(out.Warnings, w)
		}
	}
	if in.Over {
		out.End = &OutcomeEnd{Class: textPtr(in.Class), Code: textPtr(in.Code), Reason: textPtr(in.Reason),
			Cause: NewOutcomeCause(in.Code, CleanCause(in.Cause), in.CauseHidden)}
	}
	for _, d := range in.Report.Datasets {
		if d.Samples != nil && d.Unreadable > 0 {
			out.Datasets = append(out.Datasets, OutcomeDataset{Dataset: d.Dataset, Unreadable: d.Unreadable, Samples: d.Samples})
		}
	}
	return out
}

// WarningOf is a warning of a run (dataset empty) or of one of its datasets: the code of the warning, the code and the words of its cause, and whether there are
// words the caller may not read. The words are taken out of the shapes of a secret.
func WarningOf(code, dataset, causeCode, text string, hidden bool) OutcomeWarning {
	return OutcomeWarning{Code: code, Dataset: textPtr(dataset), Cause: NewOutcomeCause(causeCode, CleanCause(text), hidden)}
}

// DatasetWarning is a warning about one dataset of a run, with the words that say why.
func DatasetWarning(dataset, code, text string) OutcomeWarning {
	return WarningOf(code, dataset, code, text, false)
}

// GraphCopyWarning is the warning of a copy into FalkorDB that failed: the code the copy ended with and the words of the cause.
func GraphCopyWarning(code, cause string) OutcomeWarning {
	return WarningOf(WarnGraphCopy, "", code, cause, false)
}

// NotSentWarning is the warning of a dataset that had values of the steps before that a request did not take: one warning for the dataset, with how many values
// there were for each reason and the fixed words of the reason. The words never hold a value. Where the words were left out for a caller who may not read them
// (the counts stay), the cause is there and is not shown (ADR-0238), as it is for the other causes.
func NotSentWarning(dataset string, notSent []NotSent) (OutcomeWarning, bool) {
	if len(notSent) == 0 {
		return OutcomeWarning{}, false
	}
	var parts []string
	hidden := false
	for _, n := range notSent {
		if n.Reason == "" {
			hidden = true
			continue
		}
		parts = append(parts, strconv.Itoa(n.Count)+" values were not sent in a request: "+n.Reason)
	}
	if hidden {
		return WarningOf(WarnNotSent, dataset, WarnNotSent, "", true), true
	}
	return DatasetWarning(dataset, WarnNotSent, strings.Join(parts, "; ")), true
}

// RateReducedWarning is the warning of a dataset whose read the source slowed down: one warning for the dataset, in fixed words and numbers, never a text of the
// source. For a caller who may not inspect the source the numbers of the connection are not in the report (ConcurrentFrom is 0 then, and is at least 1 in
// every real value), so the cause is there and is not shown (ADR-0238), as it is for the other causes.
func RateReducedWarning(dataset string, rr *RateReduced) (OutcomeWarning, bool) {
	if rr == nil {
		return OutcomeWarning{}, false
	}
	if rr.ConcurrentFrom == 0 {
		return WarningOf(WarnRateReduced, dataset, WarnRateReduced, "", true), true
	}
	return DatasetWarning(dataset, WarnRateReduced, rr.words()), true
}

// words says what happened and how much it cost: the answers and the first status, the wait, and the rate of the host before and after.
func (rr *RateReduced) words() string {
	answers := strconv.Itoa(rr.Answers) + " answer"
	if rr.Answers != 1 {
		answers += "s"
	}
	text := "the source asked the read to slow down: " + answers + " of 429 or 503, the first was " + strconv.Itoa(rr.Status)
	if rr.WaitedSeconds > 0 {
		text += ", and the read waited " + strconv.Itoa(rr.WaitedSeconds) + " seconds before it sent the requests again"
	}
	return text + "; the rest of the read went slower: " + ratePair(rr.RequestsPerSecondFrom, rr.RequestsPerSecondTo) + " requests a second, from " +
		strconv.Itoa(rr.ConcurrentFrom) + " to " + strconv.Itoa(rr.ConcurrentTo) + " requests at once"
}

// ratePair is two rates as "from A to B": a rate of 0 is no limit.
func ratePair(from, to float64) string {
	f := func(r float64) string {
		if r <= 0 {
			return "no limit"
		}
		return strconv.FormatFloat(r, 'f', -1, 64)
	}
	return "from " + f(from) + " to " + f(to)
}
