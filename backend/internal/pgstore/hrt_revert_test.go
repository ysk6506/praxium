package pgstore

import (
	"database/sql"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The tests of what the retention of the history (ADR-0240) means for the history the store keeps. Their names start with hrt.

// hrtHeadSeq is the change number the KG is at.
func (r *v2wRig) hrtHeadSeq(t *testing.T) int64 {
	t.Helper()
	h, err := r.st.Head(r.ctx, r.kg.ID)
	noErr(t, "head", err)
	return h.AppliedSeq
}

// [REQ-1467] A restore takes a change that brought an object back out again. The object was retired before the change, and the registry has to say it
// still is, also when the history that held its retirement is deleted: it is retired at or before the floor of the history, and never at the change that is
// taken out (which would be a retirement that never happened).
func TestHrtARestoreOfAChangeThatBroughtAnObjectBackKeepsItRetiredByTheFloorWhenItsRetirementIsDeleted(t *testing.T) {
	r := v2wRigOf(t, graph.Options{})
	srv := r.fx.ServerID("SN-000000")
	rack := r.fx.RackID(r.fx.SiteID("S00"), "R00")
	r.v2wApply(t, r.fx.World(1, 1, 2))
	r.v2wApply(t, graph.Batch{RetireObjects: []graph.ObjectID{srv}, RetireLinks: []graph.LinkID{r.fx.MountedInID(srv, rack)}})
	retiredAt := r.hrtHeadSeq(t)
	r.v2wApply(t, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}, Links: []graph.LinkUpsert{r.fx.MountedIn(srv, rack, 1)}})
	if back := r.hrtHeadSeq(t); back <= retiredAt {
		t.Fatalf("the object came back at %d, retired at %d", back, retiredAt)
	}
	// what the retention does, by hand: the history up to the change of the retirement is gone and the floor says so
	v2rExec(t, r.admin, `DELETE FROM `+r.v2wTable("object_hist")+` WHERE seq_to <= $1`, retiredAt)
	v2rExec(t, r.admin, `DELETE FROM `+r.v2wTable("link_hist")+` WHERE seq_to <= $1`, retiredAt)
	v2rExec(t, r.admin, `UPDATE `+r.v2wTable("head")+` SET history_floor = $1`, retiredAt)
	_, err := r.app.Restore(r.ctx, r.kg.ID, retiredAt)
	noErr(t, "restore to the floor", err)
	var retired sql.NullInt64
	noErr(t, "registry", r.admin.QueryRow(`SELECT retired_seq FROM `+r.v2wTable("object")+` WHERE ref = $1`, srv.String()).Scan(&retired))
	if !retired.Valid || retired.Int64 > retiredAt {
		t.Fatalf("the object was retired at %v after the restore, it was retired at or before %d", retired, retiredAt)
	}
}
