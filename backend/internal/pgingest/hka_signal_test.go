package pgingest

import (
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-863]
func TestHkaASignalIsMarkedOnceOnEveryRowOfTheSourceAndNeverTwice(t *testing.T) {
	e, kgA := pgiOpenKG(t)
	plan := pgiPlan(t, pgiSourceJSON, pgiMappingJSON)
	kgB := e.kg(t, 2)
	e.attach(t, kgA, plan)
	e.attach(t, kgB, plan)
	if n := e.count(t, `SELECT count(*) FROM source_state WHERE signal_pending_at IS NOT NULL`); n != 0 {
		t.Fatalf("%d sources have a signal before any came", n)
	}
	if err := e.st.Signal(e.ctx, plan.Source.ID, ""); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM source_state WHERE source_id = $1 AND signal_pending_at IS NOT NULL`, plan.Source.ID); n != 2 {
		t.Errorf("%d of the 2 rows of the source have the mark", n)
	}
	first := e.text(t, `SELECT min(signal_pending_at)::text FROM source_state WHERE source_id = $1`, plan.Source.ID)
	// A signal that comes again changes no row: the time is the time of the first one.
	e.exec(t, `SELECT pg_sleep(0.05)`)
	if err := e.st.Signal(e.ctx, plan.Source.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.text(t, `SELECT max(signal_pending_at)::text FROM source_state WHERE source_id = $1`, plan.Source.ID); got != first {
		t.Errorf("the time of the mark moved from %s to %s", first, got)
	}
	// A source of no KG has nothing to mark and the call is not an error; another source is not touched.
	if err := e.st.Signal(e.ctx, "no_such_source", ""); err != nil {
		t.Errorf("a source of no KG: %v", err)
	}
	e.exec(t, `UPDATE source_state SET signal_pending_at = NULL`)
	if err := e.st.Signal(e.ctx, "other", ""); err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM source_state WHERE signal_pending_at IS NOT NULL`); n != 0 {
		t.Errorf("a signal of another source marked %d rows", n)
	}
}

// [REQ-1919]
// A mark is read with its KG and its time; taken, it is cleared and given once (a second take finds none); and put back it keeps its first time, unless another signal came in
// the meantime, which is the mark then.
func TestHkaAMarkIsReadTakenOnceAndPutBackWithItsTime(t *testing.T) {
	e, kg := pgiOpenKG(t)
	plan := pgiPlan(t, pgiSourceJSON, pgiMappingJSON)
	e.attach(t, kg, plan)
	id, kgID := plan.Source.ID, kg.ID
	if err := e.st.Signal(e.ctx, id, "nudge/msg_1"); err != nil {
		t.Fatal(err)
	}
	marks, err := e.st.PendingSignals(e.ctx, id)
	if err != nil || len(marks) != 1 || marks[0].KG != kgID || marks[0].Source != id || marks[0].Since.IsZero() || marks[0].Ref != "nudge/msg_1" {
		t.Fatalf("one mark of the source in its KG: %+v, %v", marks, err)
	}
	if other, err := e.st.PendingSignals(e.ctx, "other"); err != nil || len(other) != 0 {
		t.Fatalf("the marks of another source: %+v, %v", other, err)
	}
	if all, err := e.st.PendingSignals(e.ctx, ""); err != nil || len(all) != 1 {
		t.Fatalf("all the marks: %+v, %v", all, err)
	}
	taken, ok, err := e.st.TakeSignal(e.ctx, kgID, id)
	if err != nil || !ok || !taken.Since.Equal(marks[0].Since) || taken.Ref != "nudge/msg_1" {
		t.Fatalf("take: %+v, %v, %v", taken, ok, err)
	}
	if _, ok, err := e.st.TakeSignal(e.ctx, kgID, id); err != nil || ok {
		t.Fatalf("a second take finds no mark: %v, %v", ok, err)
	}
	if n := e.count(t, `SELECT count(*) FROM source_state WHERE signal_pending_at IS NOT NULL`); n != 0 {
		t.Fatalf("a taken mark leaves nothing behind: %d", n)
	}
	if err := e.st.PutSignalBack(e.ctx, taken); err != nil {
		t.Fatal(err)
	}
	if back, _ := e.st.PendingSignals(e.ctx, id); len(back) != 1 || !back[0].Since.Equal(taken.Since) || back[0].Ref != "nudge/msg_1" {
		t.Fatalf("put back with its time: %+v", back)
	}
	// a signal that came while the mark was out is the mark; the one put back does not replace it
	if _, _, err := e.st.TakeSignal(e.ctx, kgID, id); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `SELECT pg_sleep(0.05)`)
	if err := e.st.Signal(e.ctx, id, "nudge/msg_2"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.PutSignalBack(e.ctx, taken); err != nil {
		t.Fatal(err)
	}
	if now, _ := e.st.PendingSignals(e.ctx, id); len(now) != 1 || !now[0].Since.After(taken.Since) || now[0].Ref != "nudge/msg_2" {
		t.Fatalf("the newer mark stays: %+v", now)
	}
}

// [REQ-1919]
// Where the first signal came from stays with the mark and is the first one's (a signal that comes again changes nothing), and the cause that refused its run is kept in the
// row: it is new the first time and when its code changes, not when it comes again, its words have the shapes of a secret taken out, the states of the source say both whether
// the mark is there or not, and a run that starts clears the cause.
func TestHkaTheOriginAndTheRefusalOfASignalAreKeptInTheRow(t *testing.T) {
	e, kg := pgiOpenKG(t)
	plan := pgiPlan(t, pgiSourceJSON, pgiMappingJSON)
	e.attach(t, kg, plan)
	id := plan.Source.ID
	for _, ref := range []string{"nudge/msg_1", "nudge/msg_2"} {
		if err := e.st.Signal(e.ctx, id, ref); err != nil {
			t.Fatal(err)
		}
	}
	states, err := e.st.SignalStates(e.ctx, id)
	if err != nil || len(states) != 1 || !states[0].Pending || states[0].Ref != "nudge/msg_1" || states[0].Refused != nil {
		t.Fatalf("the mark with the first origin and no cause: %+v, %v", states, err)
	}
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	held := &ingest.SignalRefusal{Code: "ingest_source_held", Reason: "the source is on hold; password=hunter2 was in the text", At: at}
	if changed, err := e.st.NoteSignalRefusal(e.ctx, kg.ID, id, held); err != nil || !changed {
		t.Fatalf("the first cause is new: %v, %v", changed, err)
	}
	if changed, err := e.st.NoteSignalRefusal(e.ctx, kg.ID, id, held); err != nil || changed {
		t.Fatalf("the same cause again is not new: %v, %v", changed, err)
	}
	states, _ = e.st.SignalStates(e.ctx, id)
	if len(states) != 1 || states[0].Refused == nil || states[0].Refused.Code != "ingest_source_held" || !states[0].Refused.At.Equal(at) || strings.Contains(states[0].Refused.Reason, "hunter2") {
		t.Fatalf("the cause is in the row, with no secret: %+v", states)
	}
	if changed, _ := e.st.NoteSignalRefusal(e.ctx, kg.ID, id, &ingest.SignalRefusal{Code: "ingest_source_breaker_open", Reason: "cut off", At: at}); !changed {
		t.Fatal("another code is a new cause")
	}
	// the mark is taken for a run: the origin goes with it, the cause stays until a run starts
	taken, ok, err := e.st.TakeSignal(e.ctx, kg.ID, id)
	if err != nil || !ok || taken.Ref != "nudge/msg_1" {
		t.Fatalf("take: %+v, %v, %v", taken, ok, err)
	}
	states, _ = e.st.SignalStates(e.ctx, id)
	if len(states) != 1 || states[0].Pending || states[0].Ref != "" || states[0].Refused == nil || states[0].Refused.Code != "ingest_source_breaker_open" {
		t.Fatalf("no mark, no origin, the cause stays: %+v", states)
	}
	if _, err := e.st.NoteSignalRefusal(e.ctx, kg.ID, id, nil); err != nil {
		t.Fatal(err)
	}
	if states, _ = e.st.SignalStates(e.ctx, id); len(states) != 1 || states[0].Refused != nil {
		t.Fatalf("a run that started clears the cause: %+v", states)
	}
}
