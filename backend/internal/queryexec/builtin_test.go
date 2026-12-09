package queryexec

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/model"
)

func (w *world) reach(ch Channel, r Reach) (*Result, bool, error) {
	r.Caller, r.Channel, r.KGNo, r.Grade = Caller{Account: "agent"}, ch, 1, model.SensitivityOpen
	return w.exec.Reachable(context.Background(), r)
}

// [REQ-589] [REQ-596] The read of the reachable set gives the same objects as the graph function does when it is asked in SQL, with the name and the depth,
// for an agent (the MCP channel, not a person); an object that is not there is told apart from one with nothing to reach.
func TestBuiltinReachableGivesWhatTheGraphFunctionGives(t *testing.T) {
	w := newWorld(t)
	w.graph()
	res, found, err := w.reach(ChannelMCP, Reach{Ref: "ref-1", Edges: []string{"runs_on"}, Direction: "out"})
	if err != nil || !found {
		t.Fatalf("%v %v", found, err)
	}
	var got []string
	for _, row := range res.Rows {
		got = append(got, fmt.Sprintf("%v:%v", row[2], row[3]))
	}
	if want := []string{"obj2:1", "obj5:1", "obj3:2", "obj6:2", "obj4:3"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("rows %v, want %v", got, want)
	}
	if strings.Join(res.Columns, ",") != "ref,type,name,depth" {
		t.Errorf("columns %v", res.Columns)
	}
	if res, _, err = w.reach(ChannelMCP, Reach{Ref: "ref-1", Edges: []string{"runs_on"}, MaxDepth: 1}); err != nil || len(res.Rows) != 2 {
		t.Errorf("depth 1: %v %v", res, err)
	}
	if res, found, err = w.reach(ChannelMCP, Reach{Ref: "ref-8", Edges: []string{"runs_on"}}); err != nil || !found || len(res.Rows) != 0 {
		t.Errorf("an object with nothing to reach: %v %v %v", res, found, err)
	}
	if _, found, err = w.reach(ChannelMCP, Reach{Ref: "ref-999", Edges: []string{"runs_on"}}); err != nil || found {
		t.Errorf("an object that is not there: %v %v", found, err)
	}
}

// [REQ-579] [REQ-589] The budget of nodes is an error and not a shorter answer, and the names of the edges are checked before any statement is made.
func TestBuiltinReachableBudgetAndNames(t *testing.T) {
	w := newWorld(t)
	w.graph()
	if _, _, err := w.reach(ChannelMCP, Reach{Ref: "ref-1", Edges: []string{"runs_on"}, MaxNodes: 2}); reasonOf2(err) != ReasonBudget {
		t.Errorf("a budget of two nodes: %v", err)
	}
	for _, edges := range [][]string{nil, {"runs_on'); DROP TABLE x; --"}, {"Runs On"}, {"no_such_link"}} {
		_, _, err := w.reach(ChannelMCP, Reach{Ref: "ref-1", Edges: edges})
		if err == nil {
			t.Errorf("%v was not refused", edges)
		}
	}
	if (Reach{Ref: "r", Edges: []string{"a"}, Direction: "up"}).Check() == nil || (Reach{Ref: "r", Edges: []string{"a"}, MaxNodes: 2000000}).Check() == nil {
		t.Error("a direction that is not one, a budget over the hard one, were not refused")
	}
}
