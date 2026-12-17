package queryexec

import "testing"

// [REQ-1861] The hint of a cut answer counts its rows in the right number: one row is not "1 rows".
func TestTheHintOfACutAnswerCountsItsRowsInTheRightNumber(t *testing.T) {
	for n, want := range map[int]string{
		0:   "The answer was cut at 0 rows; narrow the query with WHERE, or take fewer columns, or add a LIMIT.",
		1:   "The answer was cut at 1 row; narrow the query with WHERE, or take fewer columns, or add a LIMIT.",
		200: "The answer was cut at 200 rows; narrow the query with WHERE, or take fewer columns, or add a LIMIT.",
	} {
		if got := cutHint(n); got != want {
			t.Errorf("cutHint(%d) = %q, want %q", n, got, want)
		}
	}
}
