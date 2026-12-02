package pgingest

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// ctlCutAt is a hook on the statements of a step that cancels the context at the n-th statement that does what is said (any statement when
// nothing is said), as a server that goes down.
func ctlCutAt(what string, n int, cancel context.CancelFunc) identObserver {
	seen := 0
	return func(_ *sql.Tx, w, _ string, _ []any) {
		if what == "" || w == what {
			if seen++; seen == n {
				cancel()
			}
		}
	}
}

// The hooks of the steps a cut is armed on.
var (
	ctlLinksStep = func(st *Store, o identObserver) { st.rclSeen = o }
	ctlIsoStep   = func(st *Store, o identObserver) { st.isoSeen = o }
	ctlDiffStep  = func(st *Store, o identObserver) { st.diffSeen = o }
	ctlStlStep   = func(st *Store, o identObserver) { st.stlSeen = o }
)

// ctlNoPrint is the text of a report without the fingerprint of its difference.
func ctlNoPrint(report string) string {
	return regexp.MustCompile(`"fingerprint":"[0-9a-f]*"`).ReplaceAllString(report, `"fingerprint":""`)
}

// A run whose server goes down while it gives the records the ends of their contexts, or while it makes the links of those ends, and that
// another server takes over (ADR-0138, the pages of ADR-0122): the run ends with the KG and the report of a run that was not cut off.
//
// [REQ-735]
func TestCtlARunCutOffWhileItGivesTheEndsOfTheContextsOrMakesTheirLinksIsTakenOverAndEndsAsARunThatWasNot(t *testing.T) {
	ref, rv := ctlNew(t)
	whole := ctlRun(rv, t, ctlFirst(), 0)
	want, wantReport := flwHashText(flwHead(rv, t)), flwReportText(t, whole)
	if whole.Links.Links == 0 {
		t.Fatal("the capture makes no link")
	}
	cuts := []struct {
		name  string
		step  func(*Store, identObserver)
		what  string
		n     int
		stage ingest.RunStage
	}{
		{"the first page of the ends of the contexts", ctlLinksStep, "give the records the ends their contexts declare", 1, ingest.RunComputing},
		{"a later page of the ends of the contexts", ctlLinksStep, "give the records the ends their contexts declare", 3, ingest.RunComputing},
		{"a page of the From side", ctlLinksStep, "read the ends of the From side", 2, ingest.RunComputing},
		{"a later page of the From side", ctlLinksStep, "write the references of the From ends", 3, ingest.RunComputing},
		{"inside the isolation", ctlIsoStep, "", 2, ingest.RunComputing},
		{"inside the difference", ctlDiffStep, "", 5, ingest.RunComputing},
		{"inside the cleaning", ctlStlStep, "", 6, ingest.RunSettling},
		{"the end", nil, "", 0, ""},
	}
	s, _ := ctlNew(t)
	var l ingest.RunLease
	for i, c := range cuts {
		v := flwServerOf(s, t, fmt.Sprintf("server-%d", i), nil)
		v.sizes.LinkLines = 3
		v.clock.Set(rdfT0.Add(time.Duration(i) * 5 * time.Hour))
		if i == 0 {
			l = flwOpen(v, t)
		} else {
			l = flwTakeOver(v, t, l.No)
		}
		ctx, cancel := context.WithCancel(s.e.ctx)
		if c.step != nil {
			c.step(s.e.st, ctlCutAt(c.what, c.n, cancel))
		}
		res, err := flwFlowOf(v, ctlFiles(ctlFirst())).Run(ctx, l, nil)
		cancel()
		flwWatchAll(s.e.st, nil)
		if c.step == nil {
			if err != nil || res.End.Stage != ingest.RunSucceeded {
				t.Fatalf("the run taken over came out as %+v: %v", res, err)
			}
			// the fingerprint of the difference is of the numbers the new links took (ADR-0127), and a server that went down while it made
			// links held numbers that are not given again: the rows of the difference and the KG are the same, and so is the rest of the report
			if got := ctlNoPrint(flwReportText(t, res.Report)); got != ctlNoPrint(wantReport) {
				t.Errorf("the report of the run taken over is\n%s\nand of a run that was not cut off\n%s", got, wantReport)
			}
			break
		}
		if err != nil || res.Left != ingest.LeftShutdown || flwStage(s, t, l.No) != c.stage {
			t.Fatalf("%s: a run whose server went down came out as %+v (%v), and its record is %s", c.name, res, err, flwStage(s, t, l.No))
		}
	}
	if got := flwHashText(flwHead(flwServerOf(s, t, "reader", nil), t)); got != want {
		t.Errorf("the KG of the run taken over has the hash %s, and a run that was not cut off %s", got, want)
	}
	if got := ctlLinks(s, t, true); fmt.Sprint(got) != fmt.Sprint(ctlLinks(ref, t, true)) {
		t.Errorf("the links of the run taken over are %v", got)
	}
}
