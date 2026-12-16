package duplicates_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/duplicates"
)

// ledger is a ledger of merges by the id of the absorbed object that counts how it is asked.
type ledger struct {
	into  map[string]string
	calls int
	asked int
}

func (l *ledger) step(_ context.Context, ids []string) (map[string]string, error) {
	l.calls++
	l.asked += len(ids)
	out := map[string]string{}
	for _, id := range ids {
		if to, ok := l.into[id]; ok {
			out[id] = to
		}
	}
	return out, nil
}

// [REQ-1705]
// An old id is followed through the chain of merges to the end of it, an id with no merge is not in the answer, and a cycle is not an answer.
func TestFollowMergesGoesToTheEndOfTheChainAndLeavesOutWhatHasNoMerge(t *testing.T) {
	l := &ledger{into: map[string]string{"a": "b", "b": "c", "x": "y", "p": "q", "q": "p"}}
	got, err := duplicates.FollowMerges(context.Background(), []string{"a", "b", "c", "x", "none", "p"}, l.step)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "c", "b": "c", "x": "y"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v (c has no merge, none is unknown, p and q are a cycle)", got, want)
	}
}

// [REQ-1705]
// The work is bounded by the hops and not by the size of the history: a chain that is longer than the hops is not followed, and each hop is one lookup of the ids still on the way.
func TestFollowMergesIsBoundedByTheHopsAndAsksOncePerHop(t *testing.T) {
	into := map[string]string{}
	for i := 0; i < 40; i++ {
		into[fmt.Sprintf("n%02d", i)] = fmt.Sprintf("n%02d", i+1)
	}
	l := &ledger{into: into}
	got, err := duplicates.FollowMerges(context.Background(), []string{"n00", "n35", "ghost"}, l.step)
	if err != nil {
		t.Fatal(err)
	}
	if got["n35"] != "n40" || len(got) != 1 {
		t.Fatalf("n35 is five merges from the end, n00 forty: %v", got)
	}
	if l.calls > duplicates.MaxMergeHops+1 || l.asked > 3*(duplicates.MaxMergeHops+1) {
		t.Fatalf("%d lookups for %d ids asked: not bounded by the hops", l.calls, l.asked)
	}
	exact := map[string]string{}
	for i := 0; i < duplicates.MaxMergeHops; i++ {
		exact[fmt.Sprintf("m%d", i)] = fmt.Sprintf("m%d", i+1)
	}
	got, _ = duplicates.FollowMerges(context.Background(), []string{"m0"}, (&ledger{into: exact}).step)
	if got["m0"] != fmt.Sprintf("m%d", duplicates.MaxMergeHops) {
		t.Fatalf("a chain of exactly the hops is followed: %v", got)
	}
}
