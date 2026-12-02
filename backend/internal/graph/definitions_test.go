package graph

import (
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// A request to move the definitions of a KG is whole or refused, changes what the KG has only when its number, its hash
// or its model differ (the cause does not count), and becomes the row that starts after the applied change number; a
// lease request is refused only when it names a set and the KG writes with another.
// [REQ-788] [REQ-789]
func TestAMoveOfTheDefinitionsIsWholeAndComparedByWhatItWritesWith(t *testing.T) {
	kg, err := kernel.ParseID[KGKind]("kg-gd-1")
	if err != nil {
		t.Fatal(err)
	}
	made, set := kernel.HashBytes([]byte("made")), kernel.HashBytes([]byte("set"))
	at := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	good := AdoptRequest{KG: kg, SetNo: 2, SetHash: set, ModelHash: made, Cause: DefinitionsFollow, Now: at}
	if err := good.Check(); err != nil {
		t.Fatalf("a whole request: %v", err)
	}
	bad := []AdoptRequest{good, good, good, good, good}
	bad[0].KG, bad[1].SetNo, bad[2].SetHash, bad[3].ModelHash, bad[4].Cause = KGID{}, -1, kernel.Hash{}, kernel.Hash{}, "other"
	for i, r := range bad {
		if kernel.CodeOf(r.Check()) != kernel.CodeInvalidValue {
			t.Errorf("request %d is not refused: %+v", i, r)
		}
	}
	if !DefinitionsAccept.Valid() || DefinitionCause("").Valid() {
		t.Errorf("the causes are follow and accept")
	}
	ev := good.Event(4, 2, 9)
	if ev != (DefinitionEvent{Ordinal: 4, SetNo: 2, SetHash: set, ModelHash: made, FromSeq: 10, Generation: 2, Cause: DefinitionsFollow, At: at}) {
		t.Errorf("the row of the request: %+v", ev)
	}
	accept := good
	accept.Cause = DefinitionsAccept
	other := good
	other.ModelHash = set
	for _, c := range []struct {
		what string
		req  AdoptRequest
		last DefinitionEvent
		has  bool
		want bool
	}{
		{"the set the KG has", good, ev, true, false},
		{"the set the KG has, for another cause", accept, ev, true, false},
		{"the set with another model", other, ev, true, true},
		{"a KG without a row, to another set", good, DefinitionEvent{}, false, true},
		{"a KG without a row, to the set 0 of what it was made with", AdoptRequest{SetHash: made, ModelHash: made}, DefinitionEvent{}, false, false},
	} {
		if got := c.req.Changes(c.last, c.has, made); got != c.want {
			t.Errorf("%s: changes %v, wanted %v", c.what, got, c.want)
		}
	}
	lease := LeaseRequest{KG: kg, DefinitionSetHash: set}
	if err := LeaseDefinitionsDiffer(lease, made); kernel.CodeOf(err) != CodeLeaseDefinitionsDiffer {
		t.Errorf("a lease for another set: %v", err)
	}
	if LeaseDefinitionsDiffer(lease, set) != nil || LeaseDefinitionsDiffer(LeaseRequest{KG: kg}, made) != nil {
		t.Errorf("a lease for the set the KG has, or for no set, is refused")
	}
}
