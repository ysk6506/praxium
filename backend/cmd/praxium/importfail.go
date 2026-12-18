package main

import (
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// printImportFailure writes why nothing was stored. The errors of the definitions come one to a line: those of the
// files with the file, those of the set with the document and its id; the last line counts them.
func printImportFailure(stderr io.Writer, err error, f importFlags) {
	var lines []string
	omitted := 0
	if se, ok := ingest.SetErrorsOf(err); ok {
		for _, e := range se.List {
			lines = append(lines, withCode(e.Line(), e.Code))
		}
		omitted = se.Omitted
	} else if de, ok := ingest.DefinitionErrorsOf(err); ok {
		for _, e := range de.List {
			file := f.source
			if e.Document == ingest.DocumentMapping {
				file = f.mapping
			}
			where := ""
			if e.Pointer != "" {
				where = " at " + e.Pointer
			}
			lines = append(lines, withCode(e.Document+" definition "+file+where+": "+e.Message, e.Code))
		}
		omitted = de.Omitted
	} else {
		fmt.Fprintf(stderr, "praxium: %s\n", errText(err))
		return
	}
	for _, l := range lines {
		fmt.Fprintf(stderr, "praxium: %s\n", l)
	}
	fmt.Fprintf(stderr, "praxium: nothing was stored: %d problems found in the definitions\n", len(lines)+omitted)
}

// withCode ends a line of an error with its code in brackets, the one a server names in its answer, so that the same failure reads the same on every path.
func withCode(line, code string) string {
	if code == "" {
		return line
	}
	return line + " [" + code + "]"
}
