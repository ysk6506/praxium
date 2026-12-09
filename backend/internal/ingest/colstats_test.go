package ingest

import (
	"reflect"
	"testing"
)

// [REQ-227] The statistics of a sample say, for each column, how many rows are empty, how many values differ, how long the longest is, what the values look like
// and whether the column is unique, and leave out a column whose name is a secret's.
func TestSampleStatsDescribeTheColumnsOfASample(t *testing.T) {
	rows := []map[string]string{
		{"id": "a-1", "u": "42", "when": "2030-01-02T03:04:05Z", "note": "", "api_token": "***", "mix": "1"},
		{"id": "a-2", "u": "4.5", "when": "2030-01-03", "note": "x", "api_token": "***", "mix": "yes"},
		{"id": "a-3", "u": "7", "when": "2030-01-04 00:00:00", "note": "x", "api_token": "***", "mix": "true"},
	}
	got := SampleStats([]string{"id", "u", "when", "note", "api_token", "mix", "none"}, rows)
	want := []ColumnStat{
		{Name: "id", Rows: 3, Distinct: 3, MaxLen: 3, Looks: LooksText, Unique: true},
		{Name: "u", Rows: 3, Distinct: 3, MaxLen: 3, Looks: LooksNumber, Unique: true},
		{Name: "when", Rows: 3, Distinct: 3, MaxLen: 20, Looks: LooksDateTime, Unique: true},
		{Name: "note", Rows: 3, Empty: 1, Distinct: 1, MaxLen: 1, Looks: LooksText},
		{Name: "mix", Rows: 3, Distinct: 3, MaxLen: 4, Looks: LooksMixed, Unique: true},
		{Name: "none", Rows: 3, Empty: 3, Looks: LooksEmpty},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if k := KeyCandidates(got); !reflect.DeepEqual(k, []string{"id", "u", "when", "mix"}) {
		t.Fatalf("%v", k)
	}
	if one := SampleStats([]string{"id"}, rows[:1]); one[0].Unique {
		t.Fatal("a sample of one row says nothing of uniqueness")
	}
}
