package pgingest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The objects the fourth step stages, held to the ones the old pipeline made from the same captures (TestRcpTheStagedObjectsAreTheOnes…,
// ADR-0115), frozen. The one difference the ADR names (the time a value was seen, row 1 of its table) is not part of what is held.

// frzRcpLine is an object as the old test held it: its id, name and grade, its attributes without the time each was seen, its source
// references and its content hash.
func frzRcpLine(t *testing.T, ref, name string, grade int16, doc, refs []byte, content string) string {
	t.Helper()
	return fmt.Sprintf("%s name=%q grade=%d doc=%v refs=%v content=%s", ref, name, grade, rcpWithoutTime(rcpJSON(t, doc)), rcpJSON(t, refs), content)
}

// frzRcpFrozen is, after each step of idnMoreSteps, the digest of the objects the old pipeline had of the ones the step stages.
var frzRcpFrozen = []string{"b6438c166052a0cc/4", "2ef6658bb39605b3/1", "9bc1be3f15aa860e/1", "9bc1be3f15aa860e/1", "e3b0c44298fc1c14/0", "e3b0c44298fc1c14/0",
	"40209e3ba5e0d533/2"}

// frzRcpStep runs a step up to the fourth step and gives the lines of the objects it stages.
func frzRcpStep(s *rdfSetup, t *testing.T, n int, st idnMoreStep) []string {
	t.Helper()
	at := rdfT0.Add(time.Duration(n) * 13 * time.Hour)
	l, _ := idnPipeline(s, t, pgiTexts{"ds_a": idnMoreTexts(st.a, true), "ds_b": idnMoreTexts(st.b, false)}, at, 0)
	rcpExpand(s, t, l, false)
	start := rcpStart(s, 0, 0)
	start.Seen = at.UTC().Format(time.RFC3339)
	counts, err := ingest.RunRecompute(s.e.ctx, s.e.st, l, start, ingest.NewObjectComputer(map[int64]*ingest.Plan{s.ref.SrcNo: s.plan}, rcpHasher(t, s), start))
	if err != nil {
		t.Fatal(err)
	}
	staged := rcpStaged(s, t)
	if counts.Objects != len(staged) {
		t.Errorf("step %d: the report says %d objects and %d are staged", n, counts.Objects, len(staged))
	}
	var lines []string
	for _, o := range staged {
		lines = append(lines, frzRcpLine(t, o.Ref, o.Name, o.Grade, []byte(o.Doc), []byte(o.SourceRefs), o.Content))
	}
	rcpApply(s, t)
	s.rdfSettle(t, l)
	return lines
}

// [REQ-934] [REQ-997]
func TestFrzRcpTheStagedObjectsAreTheOnesTheOldPipelineMadeFromTheSameCapturesAsFrozen(t *testing.T) {
	steps := idnMoreSteps()
	if len(frzRcpFrozen) != len(steps) {
		t.Fatalf("%d steps are frozen for %d steps", len(frzRcpFrozen), len(steps))
	}
	s := rdfNew(t, pgiPlan(t, idnMoreSource, idnMoreMapping))
	compared := 0
	for n, st := range steps {
		lines := frzRcpStep(s, t, n, st)
		compared += len(lines)
		if d := frzDigest(lines); d != frzRcpFrozen[n] {
			t.Errorf("step %d: the objects staged are %s, the old pipeline had %s:\n%s", n, d, frzRcpFrozen[n], strings.Join(lines, "\n"))
		}
	}
	if compared == 0 {
		t.Fatal("no object was compared")
	}
}
