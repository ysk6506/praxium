package pgalert_test

import (
	"context"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/alert"
)

// What the stores of the alerts forget (ADR-0219): the same checks run on the memory store and on PostgreSQL.

func keeperOf(t *testing.T, st alert.Store) alert.Keeper {
	t.Helper()
	k, ok := st.(alert.Keeper)
	if !ok {
		t.Fatalf("%T does not forget", st)
	}
	return k
}

// open makes an issue of a KG with a member and a hand-over, and resolves it at the time when that is given.
func open(t *testing.T, st alert.Store, kgID, root string, at time.Time, resolved *time.Time) string {
	t.Helper()
	ctx := context.Background()
	id := alert.IssueID(kgID, "source", root)
	op := opening(id, 1, at)
	op.KG, op.RootID = kgID, root
	ch := alert.Change{Opened: []alert.Opening{op}, Add: []alert.Member{{IssueID: id, Kind: "source", ID: root, State: "failing"}},
		Deliveries: []alert.Delivery{delivery(id, 1, alert.EventOpened, at)}}
	if err := st.Apply(ctx, ch); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Silence(ctx, alert.Silence{IssueID: id, By: "ops", From: at, Until: at.Add(time.Hour), Reason: "test"}); err != nil {
		t.Fatal(err)
	}
	if resolved != nil {
		if err := st.Apply(ctx, alert.Change{Resolved: []alert.Resolution{{IssueID: id, Recurrence: 1, At: *resolved}}}); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// [REQ-1284] the issues of a KG that is gone go with what belongs to them (occurrences, members, silences and hand-overs), the issues of another KG stay, and a
// KG with nothing left is not listed.
func TestTheIssuesOfAKgAreForgotten(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			k := keeperOf(t, st)
			gone := open(t, st, "kg-1", "src_a", epoch, nil)
			stay := open(t, st, "kg-2", "src_a", epoch, nil)
			if got, err := k.KGsKept(ctx); err != nil || len(got) != 2 {
				t.Fatalf("the KGs that are kept: %v %v", got, err)
			}
			if n, err := k.ForgetKG(ctx, "kg-1"); err != nil || n != 1 {
				t.Fatalf("%d %v", n, err)
			}
			if _, found, _ := st.Issue(ctx, gone); found {
				t.Error("the issue of the KG is still there")
			}
			if ds, _ := st.Deliveries(ctx, gone); len(ds) != 0 {
				t.Errorf("the hand-overs of the issue: %v", ds)
			}
			if sl, _ := st.Silences(ctx, gone); len(sl) != 0 {
				t.Errorf("the silences of the issue: %v", sl)
			}
			if occ, _ := st.Occurrences(ctx, gone); len(occ) != 0 {
				t.Errorf("the occurrences of the issue: %v", occ)
			}
			if _, found, _ := st.Issue(ctx, stay); !found {
				t.Error("the issue of the other KG went")
			}
			if ds, _ := st.Deliveries(ctx, stay); len(ds) != 1 {
				t.Errorf("the hand-over of the other KG: %v", ds)
			}
			if got, _ := k.KGsKept(ctx); len(got) != 1 || got[0] != "kg-2" {
				t.Errorf("after: %v", got)
			}
		})
	}
}

// [REQ-1284] an issue that was resolved before the time goes, and one that was resolved after it, and one that is open however old, stay.
func TestResolvedIssuesAreForgottenByAge(t *testing.T) {
	ctx := context.Background()
	for name, st := range stores(t) {
		t.Run(name, func(t *testing.T) {
			k := keeperOf(t, st)
			early, late := epoch.Add(time.Hour), epoch.Add(200*24*time.Hour)
			old := open(t, st, "kg-1", "src_old", epoch, &early)
			recent := open(t, st, "kg-1", "src_recent", epoch, &late)
			still := open(t, st, "kg-1", "src_open", epoch, nil)
			n, more, err := k.Prune(ctx, epoch.Add(100*24*time.Hour))
			if err != nil || n != 1 || more {
				t.Fatalf("%d %v %v", n, more, err)
			}
			if _, found, _ := st.Issue(ctx, old); found {
				t.Error("the issue resolved long ago is still there")
			}
			if ds, _ := st.Deliveries(ctx, old); len(ds) != 0 {
				t.Errorf("its hand-overs: %v", ds)
			}
			for _, id := range []string{recent, still} {
				if _, found, _ := st.Issue(ctx, id); !found {
					t.Errorf("%s went", id)
				}
			}
		})
	}
}
