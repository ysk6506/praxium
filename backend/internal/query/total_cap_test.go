package query

import (
	"encoding/json"
	"strings"
	"testing"
)

// [REQ-1500]
func TestCapTotalSaysTheCapAndAtLeastAboveIt(t *testing.T) {
	tests := []struct {
		name     string
		total    int
		limit    int
		want     int
		relation string
	}{
		{"below the cap is exact", 9_999, 0, 9_999, TotalEqual},
		{"at the cap is exact", 10_000, 0, 10_000, TotalEqual},
		{"above the cap is the cap and at least", 10_001, 0, 10_000, TotalAtLeast},
		{"a set cap", 51, 50, 50, TotalAtLeast},
		{"zero matches", 0, 50, 0, TotalEqual},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, relation := CapTotal(tt.total, tt.limit)
			if got != tt.want || relation != tt.relation {
				t.Fatalf("CapTotal(%d, %d) = %d %s, want %d %s", tt.total, tt.limit, got, relation, tt.want, tt.relation)
			}
		})
	}
}

// [REQ-1500]
func TestResultCompleteAlwaysSaysHowExactTheTotalIs(t *testing.T) {
	text := func(rc ResultComplete) string {
		b, err := json.Marshal(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := text(ResultComplete{Total: 3, Returned: 3}); !strings.Contains(got, `"total_relation":"eq"`) {
		t.Fatalf("an unset relation is eq: %s", got)
	}
	if got := text(ResultComplete{Total: 10_000, TotalRelation: TotalAtLeast}); !strings.Contains(got, `"total_relation":"gte"`) {
		t.Fatalf("gte is written as it is: %s", got)
	}
}

// [REQ-1502]
func TestFindDataLeavesTheCountsOutUnlessTheyWereAskedFor(t *testing.T) {
	data := FindData{CountsByType: []TypeCount{{ObjectType: "Rack", Count: 2}}, Items: []FindItem{{ObjectID: "o1"}}}
	b, _ := json.Marshal(data)
	if strings.Contains(string(b), "counts_by_type") {
		t.Fatalf("counts that were not asked for are in the answer: %s", b)
	}
	data.HasCounts = true
	b, _ = json.Marshal(data)
	if !strings.Contains(string(b), `"counts_by_type":[{"object_type":"Rack","count":2,"count_relation":"eq"}]`) {
		t.Fatalf("the counts, with how exact each is: %s", b)
	}
	empty, _ := json.Marshal(FindData{HasCounts: true})
	if !strings.Contains(string(empty), `"counts_by_type":[]`) {
		t.Fatalf("asked counts of nothing are an empty list: %s", empty)
	}
	if !(FindInput{}).WantsCounts() || (FindInput{Common: Common{Shape: ShapeItems}}).WantsCounts() || !(FindInput{Common: Common{Shape: ShapeItems}, CountsByType: true}).WantsCounts() {
		t.Fatal("the summary shape always has the counts; the items shape only when asked")
	}
}
