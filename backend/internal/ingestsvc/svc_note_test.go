package ingestsvc_test

import (
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// svcNotes collects what the service tells of how a run goes (Config.Note) and of the versions it seals (Config.Sealed).
type svcNotes struct {
	mu     sync.Mutex
	notes  []ingestsvc.RunNote
	sealed []graph.Version
}

func (n *svcNotes) note(x ingestsvc.RunNote) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.notes = append(n.notes, x)
}

func (n *svcNotes) seal(v graph.Version) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sealed = append(n.sealed, v)
}

// [REQ-1313] [REQ-1314]
// A run is told once as started with its trigger, then at each stage it comes to (each with the stage before it), and while it receives with the rows it has
// taken in; a second run of the source is told the rows the first one took as the total it expects. A run that ended is told its own end elsewhere
// (Config.Changed), so no note says "succeeded".
func TestSvcARunTellsItsStartItsStagesAndItsRows(t *testing.T) {
	e := svcOpen(t)
	e.svcDefine()
	told := &svcNotes{}
	a, _ := e.svcService("srv-a", func(c *ingestsvc.Config) { c.Note = told.note; c.Sealed = told.seal })
	first, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	if d := e.svcAwait(first); d.res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run came out as %+v: %v", d.res, d.err)
	}
	second, err := a.Start(e.ctx, "svc", "src_inv", nil)
	if err != nil {
		t.Fatal(err)
	}
	e.svcAwait(second)
	told.mu.Lock()
	defer told.mu.Unlock()
	started := map[int64]int{}
	var stages, rows []ingestsvc.RunNote
	for _, n := range told.notes {
		switch {
		case n.Started:
			started[n.Run]++
			if n.Trigger != ingest.TriggerManual || n.Source != "src_inv" || n.KG != e.kg.ID {
				t.Errorf("start: %+v", n)
			}
		case n.Progress:
			rows = append(rows, n)
		default:
			stages = append(stages, n)
		}
	}
	if started[first] != 1 || started[second] != 1 {
		t.Errorf("starts: %v", started)
	}
	if len(stages) == 0 || stages[0].Stage != ingest.RunReceiving || stages[0].From != "" {
		t.Errorf("stages: %+v", stages)
	}
	for _, s := range stages {
		if s.Stage.Over() || s.Stage == ingest.RunAwaitingConfirmation {
			t.Errorf("a stage that is told by another event: %+v", s)
		}
	}
	if len(rows) == 0 {
		t.Fatal("no rows were told")
	}
	var expected, firstRows int64
	for _, n := range rows {
		if n.Run == first && n.Rows > firstRows {
			firstRows = n.Rows
		}
		if n.Run == first && n.Expected != 0 {
			t.Errorf("the first run of a source has nothing to expect: %+v", n)
		}
		if n.Run == second {
			expected = n.Expected
		}
	}
	if firstRows == 0 || expected != firstRows {
		t.Errorf("the first run took %d rows and the second expected %d", firstRows, expected)
	}
	if len(told.sealed) == 0 {
		t.Errorf("no version was told as sealed")
	}
}
