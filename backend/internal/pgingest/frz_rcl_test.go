package pgingest

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// The links the new flow stages from two sources of one KG, held to the ones the old pipeline made from the same captures
// (TestRclTheStagedLinksAreTheOnesTheOldPipelineMakes…, ADR-0122), frozen.

// frzRclLine is a link as the old test held it: its id, its ends, grade and basis, its attributes without the time each was seen, its
// source references and its content hash.
func frzRclLine(t *testing.T, ref, src, dst, grade, basis string, doc, refs []byte, content string) string {
	t.Helper()
	return fmt.Sprintf("%s %s>%s grade=%s basis=%s doc=%v refs=%v content=%s", ref, src, dst, grade, basis, rcpWithoutTime(rcpJSON(t, doc)),
		rcpJSON(t, refs), content)
}

// frzRclStaged is the lines of the links staged.
func frzRclStaged(t *testing.T, staged map[string]rclLink) []string {
	t.Helper()
	var out []string
	for _, l := range staged {
		out = append(out, frzRclLine(t, l.Ref, l.Src, l.Dst, l.Grade, l.Basis, []byte(l.Doc), []byte(l.SourceRefs), l.Content))
	}
	return out
}

// frzRclFrozen is, after each step of rclSteps, the digest of the links the old pipeline had (the ones the two sources staged).
var frzRclFrozen = []string{"078c0ebeab216750/4", "55b24e533012228e/5", "66663839a7c8a2c7/3", "66663839a7c8a2c7/3", "66663839a7c8a2c7/3", "55c500f447f12a53/6",
	"2353abfacbb4ce60/6"}

// frzRclProblemsFrozen is, for each step and each of the two sources, the problems of the link kinds the old pipeline told (kind/dataset/key),
// but the ones of records a rule filtered out; frzRclHeldFrozen is the ones of those records, which the new flow does not tell (ADR-0052
// decision 3, REQ-435).
var (
	frzRclProblemsFrozen = [][2]string{
		{"", ""},
		{"link_conflict/ds_sv/SV1", "link_conflict/ds_mt/M7"},
		{"link_target_ambiguous/ds_sv/SV1 link_target_ambiguous/ds_sv/SV1b", "link_target_ambiguous/ds_mt/M7 link_target_ambiguous/ds_mt/M9"},
		{"link_target_ambiguous/ds_sv/SV1 link_target_ambiguous/ds_sv/SV1b link_target_missing/ds_sv/SV4", "link_target_ambiguous/ds_mt/M9 link_target_missing/ds_mt/M7"},
		{"link_target_ambiguous/ds_sv/SV1 link_target_ambiguous/ds_sv/SV1b link_target_missing/ds_sv/SV4", "link_target_ambiguous/ds_mt/M7"},
		{"", ""},
		{"", ""},
	}
	frzRclHeldFrozen = [][2]string{{"", ""}, {"", ""}, {"", ""}, {"link_target_ambiguous/ds_sv/SV2h", ""}, {"link_target_ambiguous/ds_sv/SV2h", ""}, {"", ""}, {"", ""}}
)

// [REQ-864] [REQ-997]
func TestFrzRclTheStagedLinksAreTheOnesTheOldPipelineMadeFromTheSameCapturesAsFrozen(t *testing.T) {
	steps := rclSteps()
	if len(frzRclFrozen) != len(steps) || len(frzRclProblemsFrozen) != len(steps) || len(frzRclHeldFrozen) != len(steps) {
		t.Fatalf("%d, %d and %d steps are frozen for %d steps", len(frzRclFrozen), len(frzRclProblemsFrozen), len(frzRclHeldFrozen), len(steps))
	}
	k := rclTwo(t, rclMappingBOwn)
	compared, problems, held, ofHeld, ofB := 0, 0, 0, 0, 0
	for n, st := range steps {
		union, got, links := frzRclStep(k, t, n, st)
		ofB += links[1]
		for i := range got {
			problems += len(got[i])
			if strings.Join(got[i], " ") != frzRclProblemsFrozen[n][i] {
				t.Errorf("step %d source %d: the new flow tells %v, the old pipeline told %q", n, i, got[i], frzRclProblemsFrozen[n][i])
			}
			for _, h := range strings.Fields(frzRclHeldFrozen[n][i]) {
				ofHeld++
				if strings.Contains(" "+strings.Join(got[i], " ")+" ", " "+h+" ") {
					t.Errorf("step %d source %d: the new flow tells %s, of a record a rule filtered out", n, i, h)
				}
			}
		}
		lines := frzRclStaged(t, union)
		compared += len(lines)
		if d := frzDigest(lines); d != frzRclFrozen[n] {
			t.Errorf("step %d: the links staged are %s, the old pipeline had %s:\n%s", n, d, frzRclFrozen[n], strings.Join(lines, "\n"))
		}
		if n == 3 {
			held = len(union)
		}
	}
	// the case has links, problems, a step with a held record, and a held record the old pipeline told (the difference is there to be seen)
	if compared == 0 || problems == 0 || held == 0 || ofHeld == 0 || ofB == 0 {
		t.Fatalf("the case compares nothing: links %d (of the second source %d), problems %d, links of the step with a held record %d, problems of held records %d",
			compared, ofB, problems, held, ofHeld)
	}
}

// frzRclStep runs a step of the two sources up to their links and gives the links staged by the two, the problems of each and how many
// links each staged.
func frzRclStep(k rclKnown, t *testing.T, n int, st rclStep) (map[string]rclLink, [2][]string, [2]int) {
	t.Helper()
	at := rdfT0.Add(time.Duration(n) * 13 * time.Hour)
	texts := [2]pgiTexts{rclTextsA(st.racks, st.servers, st.vms), rclTextsB(rclOwnRacks(st.racks), st.mounts)}
	union := map[string]rclLink{}
	var problems [2][]string
	var links [2]int
	for i, s := range []*rdfSetup{k.a, k.b} {
		l := rclPrepare(s, t, texts[i], at, true)
		counts := rclDo(s, t, l, rclPlans(s), 0)
		staged := rclStaged(s, t)
		if counts.Links != len(staged) {
			t.Errorf("step %d source %d: the report says %d links and %d are staged", n, i, counts.Links, len(staged))
		}
		for ref, row := range staged {
			union[ref] = row
		}
		links[i] = len(staged)
		problems[i] = rclProblems(s, t)
		rcpApply(s, t)
		s.rdfSettle(t, l)
	}
	return union, problems, links
}
