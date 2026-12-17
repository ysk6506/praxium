package main

import (
	"context"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// [REQ-1894]
// A stop ends the context of the whole copy that runs for the KG and no other, says false when none runs, and a copy that ended on its own is not stopped again.
func TestRstStopEndsTheCopyOfTheKGThatRunsAndNoOther(t *testing.T) {
	c := &falkorCopy{base: context.Background()}
	one, err := kernel.ParseID[graph.KGKind]("kg-0000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	two, err := kernel.ParseID[graph.KGKind]("kg-0000000000000002")
	if err != nil {
		t.Fatal(err)
	}
	if c.stop(one) {
		t.Fatal("a stop of a copy that does not run")
	}
	ctxOne, doneOne := c.cancelable(one)
	ctxTwo, doneTwo := c.cancelable(two)
	defer doneTwo()
	if !c.stop(one) {
		t.Fatal("the copy that runs was not stopped")
	}
	if ctxOne.Err() == nil || ctxTwo.Err() != nil {
		t.Errorf("the stop ended %v for the first and %v for the second", ctxOne.Err(), ctxTwo.Err())
	}
	doneOne()
	if c.stop(one) {
		t.Error("a copy that is over was stopped")
	}
	_, doneAgain := c.cancelable(one)
	doneAgain()
	if c.stop(one) {
		t.Error("a copy that ended on its own was stopped")
	}
}
