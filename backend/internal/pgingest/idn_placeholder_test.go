package pgingest

import (
	"strings"
	"testing"
)

// The sizes of the two sources of the test of a placeholder value: the larger one holds four times the records, all of which but one in ten give one value of one key.
const (
	idnPlaceholderSmall = 300
	idnPlaceholderLarge = 1_200
)

// idnPlaceholderRows are the places of idnPlaceRows where every record that keeps its tag gives the same placeholder for it, so that one value of the key of the tag
// is given by every such record with another key of the name.
func idnPlaceholderRows(n int, withNew bool, tag func(i int) string) string {
	return idnPlaceRows(n, withNew, func(i int) string {
		if value := tag(i); !strings.HasPrefix(value, "T") {
			return value
		}
		return "N/A"
	})
}

// [REQ-883]
// A value of a key that very many records give with other keys of their own, as a placeholder of a source does, is nobody's (ADR-0266 decision 2). The range takes in
// every record that gives it (decision 9), and what the statements of the identification read in all goes with that number, not with its square.
func TestIdnAValueVeryManyRecordsGiveIsNotReadByTheSquareOfTheirNumber(t *testing.T) {
	read := map[int]float64{}
	for _, n := range []int{idnPlaceholderSmall, idnPlaceholderLarge} {
		plans := &idnPlans{most: map[string]*idnRead{}}
		took, counts := idnScaledInto(t, n, 100, true, idnPlaceholderRows, plans)
		t.Logf("%d records: the second run identified in %v and read %.0f rows, %+v", n, took, plans.all, counts)
		if counts.Seeded < n/2 {
			t.Fatalf("the records of the placeholder are not in the range: %+v", counts)
		}
		read[n] = plans.all
	}
	// four times the records: by the square it would be sixteen times
	if small, large := read[idnPlaceholderSmall], read[idnPlaceholderLarge]; large > 8*small {
		t.Errorf("the identification read %.0f rows for %d records and %.0f for %d", small, idnPlaceholderSmall, large, idnPlaceholderLarge)
	}
}
