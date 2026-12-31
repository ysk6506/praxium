package pgingest

import (
	"strings"
	"testing"
)

// The sizes of the two sources of the test of a placeholder value: the larger one holds three times the records, all of which give one value of one key.
const (
	idnPlaceholderSmall = 2_000
	idnPlaceholderLarge = 6_000
)

// idnPlaceholderRows are the places of idnPlaceRows where every record that keeps its tag gives the same placeholder for it, so that one value of the key of the tag
// is given by every record with another key of the name.
func idnPlaceholderRows(n int, withNew bool, tag func(i int) string) string {
	return idnPlaceRows(n, withNew, func(i int) string {
		if value := tag(i); !strings.HasPrefix(value, "T") {
			return value
		}
		return "N/A"
	})
}

// [REQ-883]
// A value of a key that very many records give with other keys of their own, as a placeholder of a source does, is nobody's (ADR-0266 decision 2). What a unit reads of
// the registry does not grow with the number of the records that give it, so the range and the ids of the groups do not take time by the square of that number.
func TestIdnAValueVeryManyRecordsGiveDoesNotMakeAUnitReadThemAll(t *testing.T) {
	const size = 100
	var small, large idnPlanRun
	t.Run("measurements", func(t *testing.T) {
		for _, r := range []struct {
			name string
			n    int
			into *idnPlanRun
		}{{"small", idnPlaceholderSmall, &small}, {"large", idnPlaceholderLarge, &large}} {
			t.Run(r.name, func(t *testing.T) {
				t.Parallel()
				read, took, counts := idnScaledWith(t, r.n, size, true, idnPlaceholderRows)
				t.Logf("%d records: the second run identified in %v, %+v", r.n, took, counts)
				*r.into = idnPlanRun{read: read, counts: counts}
			})
		}
	})
	if t.Failed() {
		t.FailNow()
	}
	if large.counts.NewObjects == 0 || len(small.read) < 10 {
		t.Fatalf("%d statements, %+v", len(small.read), large.counts)
	}
	idnCheckReads(t, small.read, large.read, 40*size, 1.5)
}
