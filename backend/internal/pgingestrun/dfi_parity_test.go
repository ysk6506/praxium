package pgingestrun

import (
	"context"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strings"
	"testing"
	"time"
)

// dfiParitySteps are the captures of the first source, 13 hours apart: the first run; a server whose position changes and one that moves
// to another rack, a virtual machine and a rack that are not seen any more (the rack's server says it still); the same twice, so that the
// two that are not seen are closed and their objects retire, the rack with the links at it.
func dfiParitySteps() []pgingestrig.PgiTexts {
	first := pgingestrig.RclTextsA(dfiRacks, dfiServers, []string{"u1", "u2"})
	moved := pgingestrig.RclTextsA([]string{"RA,RK1", "RC,RK3"}, []string{"SV1,Zorvane,sn1,RK1,5,on", "SV2,Zorvane,sn2,RK2,2,on", "SV3,Zorvane,sn3,RK3,3,on"}, []string{"u1"})
	return []pgingestrig.PgiTexts{first, moved, moved, moved, moved}
}

// dfiMappingRetire is the mapping of the first source whose feeds retire the objects they make once nothing shows them.
var dfiMappingRetire = strings.ReplaceAll(pgingestrig.RclMappingA, `"creates_objects":true`, `"creates_objects":true,"retires_objects":true`)

// [REQ-961] [REQ-970]
func TestDfiTheKGTheStagedApplyWritesIsTheOneTheOldPipelineMakesFromTheSameCaptures(t *testing.T) {
	o := pgingestrig.RcpOldNew(t, pgingestrig.RclSourceA, dfiMappingRetire)
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.RclSourceA, dfiMappingRetire))
	k := dfiApplierOf(s, t)
	retired := 0
	for n, texts := range dfiParitySteps() {
		at := pgingestrig.RdfT0.Add(time.Duration(n) * 13 * time.Hour)
		for name, text := range texts {
			o.Fetch.Text[name] = text
		}
		o.Clock.Set(at)
		if _, err := o.Runner.Run(context.Background(), o.Plan, o.Kg.ID); err != nil {
			t.Fatalf("step %d: the old run: %v", n, err)
		}
		counts := dfiStep(s, t, k, texts, at, false)
		retired += counts.Of(ingest.DiffObject, ingest.DiffRetired)
		old, err := o.Runner.Store.Head(context.Background(), o.Kg.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := dfiHead(s, t, k); !got.Equal(old.Hash) {
			t.Errorf("step %d: the state hash of the new flow is %+v over %d rows and the old pipeline's %+v over %d", n, got.Sum, got.Rows, old.Hash.Sum, old.Hash.Rows)
			t.Log(dfiKGText(s, t))
		}
	}
	if retired < 2 {
		t.Errorf("the steps retired %d objects", retired)
	}
}
