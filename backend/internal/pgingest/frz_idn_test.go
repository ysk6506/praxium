package pgingest

import (
	"slices"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The objects the identification makes, held to the ones the old pipeline made from the same captures (TestIdnTheObjectsTheIdentification…
// and TestIdnTwoDatasets…, ADR-0108), frozen.

// frzIdnFrozen is, after each step of idnParitySteps, the digest of the ids of the objects the old pipeline had then: a step that is not
// exact (two rows that make one object from two keys, whose id is the key the pipeline met first) is held by the number only, as before.
var frzIdnFrozen = []string{"e1a129fb0d2c690f/3", "260d6b913fba2548/4", "260d6b913fba2548/4", "b0395309c153a12b/5", "d752966daa72b102/6", "d752966daa72b102/6",
	"d752966daa72b102/6"}

// frzIdnStep runs a step of the identification of the servers and gives the ids of the objects there are then.
func frzIdnStep(s *rdfSetup, t *testing.T, n int, st idnParityStep) []string {
	t.Helper()
	text := "asset_id,serial,manufacturer,uuid\n" + idnJoin(st.rows...)
	l, _ := idnPipeline(s, t, pgiTexts{"ds_s": text}, rdfT0.Add(time.Duration(n)*time.Hour), 0)
	idnApply(s, t)
	s.rdfSettle(t, l)
	return idnNewObjects(t, s)
}

// frzHas says that the ids are the frozen ones and apart others (at most one: a group of two serial numbers is two objects, ADR-0266 decision 2.4).
func frzHas(refs []string, apart int, frozen string) bool {
	if apart == 0 {
		return frzDigest(refs) == frozen
	}
	for i := range refs {
		if frzDigest(slices.Delete(slices.Clone(refs), i, i+1)) == frozen {
			return apart == 1
		}
	}
	return false
}

// [REQ-885] [REQ-997]
func TestFrzIdnTheObjectsTheIdentificationMakesAreTheOnesTheOldPipelineMadeFromTheSameCapturesAsFrozen(t *testing.T) {
	steps := idnParitySteps()
	if len(frzIdnFrozen) != len(steps) {
		t.Fatalf("%d steps are frozen for %d steps", len(frzIdnFrozen), len(steps))
	}
	s := rdfNew(t, pgiPlan(t, idnServerSource, idnServerMapping))
	total, apart := 0, 0
	for n, st := range steps {
		refs := frzIdnStep(s, t, n, st)
		total += st.groups
		apart += st.apart
		if len(refs) != total+apart || frzCount(frzIdnFrozen[n]) != total {
			t.Errorf("step %d: %d objects in the identification and %d in the old pipeline, want %d", n, len(refs), frzCount(frzIdnFrozen[n]), total)
		}
		if got := frzDigest(refs); st.exact && !frzHas(refs, apart, frzIdnFrozen[n]) {
			t.Errorf("step %d: the ids are %v (%s), the old pipeline made %s", n, refs, got, frzIdnFrozen[n])
		}
	}
}

// frzIdnMoreFrozen is, after each step of idnMoreSteps, the digest of the ids of every object the old pipeline had made by then (the ones it
// had taken away too).
var frzIdnMoreFrozen = []string{"e468c202c0d50aaf/4", "1e3eeeb369f7c9ed/5", "1e3eeeb369f7c9ed/5", "1e3eeeb369f7c9ed/5", "1e3eeeb369f7c9ed/5", "1e3eeeb369f7c9ed/5",
	"1e3eeeb369f7c9ed/5"}

// frzIdnMoreStep runs a step of the two datasets and gives the ids of the objects there are then and the counts of the identification.
func frzIdnMoreStep(s *rdfSetup, t *testing.T, n int, st idnMoreStep) ([]string, ingest.IdentifyCounts) {
	t.Helper()
	at := rdfT0.Add(time.Duration(n) * 13 * time.Hour)
	l, counts := idnPipeline(s, t, pgiTexts{"ds_a": idnMoreTexts(st.a, true), "ds_b": idnMoreTexts(st.b, false)}, at, 0)
	idnApply(s, t)
	s.rdfSettle(t, l)
	return idnNewObjects(t, s), counts
}

// [REQ-885] [REQ-997]
func TestFrzIdnTwoDatasetsThreeKindsOfKeyARepeatedKeyAndARecordThatIsClosedMakeTheObjectsTheOldPipelineMadeAsFrozen(t *testing.T) {
	steps := idnMoreSteps()
	if len(frzIdnMoreFrozen) != len(steps) {
		t.Fatalf("%d steps are frozen for %d steps", len(frzIdnMoreFrozen), len(steps))
	}
	s := rdfNew(t, pgiPlan(t, idnMoreSource, idnMoreMapping))
	for n, st := range steps {
		refs, counts := frzIdnMoreStep(s, t, n, st)
		if got := frzDigest(refs); got != frzIdnMoreFrozen[n] {
			t.Errorf("step %d: the identification has made %v (%s), the old pipeline %s (%+v)", n, refs, got, frzIdnMoreFrozen[n], counts)
		}
		if counts.Unresolved != 0 || counts.Unsettled != 0 {
			t.Errorf("step %d: %+v", n, counts)
		}
	}
}
