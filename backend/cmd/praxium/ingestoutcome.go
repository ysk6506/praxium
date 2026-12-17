package main

import (
	"io"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// How `praxium ingest run` shows the outcome of a run (ADR-0250): the outcome is made once (ingest.RunOutcome), and the text and -json draw it as it is, as the
// REST answer does. The command runs on the computer of the person who reads it and holds the sources it reads, so it shows the words of a cause and the lines
// that could not be read to them as a caller who may inspect the sources reads them.

// cliSampleLines is how many lines that could not be read the text of a run names for each dataset; the rest are counted (-json and the REST answer name
// up to ingest.MaxLineSamples).
const cliSampleLines = 3

// outcomeOf is the outcome of the run shown: its end with the cause the run ended with, the lines of its datasets that could not be read, and the warnings
// that came after it (the copy into FalkorDB).
func (s cliShown) outcomeOf() ingest.RunOutcome {
	warnings := make([]ingest.OutcomeWarning, 0, len(s.warnings))
	for _, w := range s.warnings {
		warnings = append(warnings, ingest.WarningOf(w.Code, w.Dataset, w.CauseCode, w.Cause, false))
	}
	end := s.res.End
	return ingest.OutcomeOf(ingest.OutcomeInput{Over: end.Stage != "", Class: string(end.Class), Code: end.Code, Reason: end.Reason, Cause: s.res.Cause,
		Report: s.res.Report, Warnings: warnings})
}

// printCause prints the cause a run that failed ended with, in one line, and then the warnings after it.
func printCause(out io.Writer, o ingest.RunOutcome) {
	if o.End != nil && o.End.Cause != nil && o.End.Cause.Text != nil {
		writeLine(out, "  cause: %s", *o.End.Cause.Text)
	}
	for _, w := range o.Warnings {
		if w.Cause != nil && w.Cause.Text != nil {
			writeLine(out, "  warning %s: %s", w.Code, *w.Cause.Text)
		}
	}
}

// printUnreadable prints the first lines of each dataset that could not be read, with why, and how many more there are (the counts of the dataset are in its
// line above; the lines are the report's samples, because a line has no record and so no line of the problems of the source).
func printUnreadable(out io.Writer, o ingest.RunOutcome) {
	for _, d := range o.Datasets {
		if d.Samples == nil {
			continue
		}
		shown := 0
		for _, it := range d.Samples.Items {
			if shown == cliSampleLines {
				break
			}
			writeLine(out, "  unreadable %s%s", d.Dataset, sampleWords(it))
			shown++
		}
		if more := d.Unreadable - shown; more > 0 {
			writeLine(out, "  ... %d more lines of %s that could not be read (%d in all; the reason of each is in the report of the run: -json, report.datasets[].samples)", more, d.Dataset, d.Unreadable)
		}
	}
}

// sampleWords is a line that could not be read as the text of a run says it: where it is, the column, the code of the parser, and its words.
func sampleWords(it ingest.LineSample) string {
	text := " line=" + strconv.Itoa(it.Line)
	if it.Where != "" {
		text += " where=" + it.Where
	}
	if it.Column != "" {
		text += " column=" + it.Column
	}
	// the words of the parser begin with its code, which the line says once
	text += " code=" + it.Code
	if words := strings.TrimPrefix(it.Text, it.Code+": "); words != it.Code { // a parser that gives only its code has no words to say after it
		text += ": " + words
	}
	return text
}

// causeTail is the words that follow the reason of a failed run in the error the command stops with: the cause, when the run has one.
func causeTail(o ingest.RunOutcome) string {
	if o.End != nil && o.End.Cause != nil && o.End.Cause.Text != nil {
		return " (cause: " + *o.End.Cause.Text + ")"
	}
	return ""
}
