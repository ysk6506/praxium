package pgstore

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The tests of the retention of the history (ADR-0240) on a small KG: the rows a round deletes and the rows it keeps, what a read under the floor gets, and what
// keeps a round from moving a floor. Their names start with hrt.

const hrtDay = 24 * time.Hour

// hrtNow is the time the rounds run at. The applies of the rig are at 2030-01-01, and the lease of the rig is over long before this.
var hrtNow = time.Date(2030, 6, 1, 0, 0, 0, 0, time.UTC)

// hrtScene is a KG with changes of known ages: change k (seqs[k]) was applied ages[k] days before hrtNow.
type hrtScene struct {
	*v2wRig
	seqs []int64
}

// hrtSceneOf applies the world and then one change of a model, five times, so that there are rows of history to delete, and gives each change its age. The lease is
// kept (a seal needs it) until the scene is set up.
func hrtSceneOf(t *testing.T, ages ...int) *hrtScene { return hrtSealedSceneOf(t, nil, ages...) }

// hrtSealedSceneOf is hrtSceneOf that seals a version after the changes whose places (from 0) are given.
func hrtSealedSceneOf(t *testing.T, sealAfter []int, ages ...int) *hrtScene {
	t.Helper()
	r := v2wRigOf(t, graph.Options{})
	s := &hrtScene{v2wRig: r}
	for k := range ages {
		if k == 0 {
			r.v2wApply(t, r.fx.World(1, 1, 2))
		} else {
			r.v2wApply(t, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", fmt.Sprintf("M%d", k+1))}})
		}
		s.seqs = append(s.seqs, r.hrtHeadSeq(t))
		for _, at := range sealAfter {
			if at == k {
				_, err := r.app.Seal(r.ctx, r.kg.ID, r.lease, graph.SealSync)
				noErr(t, "seal", err)
			}
		}
	}
	s.age(t, ages)
	return s
}

// age sets the time each change was applied at: ages[k] days before hrtNow.
func (s *hrtScene) age(t *testing.T, ages []int) {
	t.Helper()
	var from int64
	for k, seq := range s.seqs {
		v2rExec(t, s.admin, `UPDATE `+s.v2wTable("change_batch")+` SET applied_at = $1 WHERE change_seq > $2 AND change_seq <= $3`, hrtNow.Add(-time.Duration(ages[k])*hrtDay), from, seq)
		from = seq
	}
}

// release gives the lease up, as a server does that is not applying.
func (s *hrtScene) release(t *testing.T) {
	t.Helper()
	noErr(t, "release", s.app.Release(s.ctx, s.lease))
}

// prune makes a round with the policy.
func (s *hrtScene) prune(t *testing.T, pol PrunePolicy) PruneResult {
	t.Helper()
	res, err := s.st.PruneHistory(s.ctx, s.kg.ID, pol, hrtNow)
	noErr(t, "round", err)
	return res
}

// count counts the rows of a table of the KG that a condition picks.
func (s *hrtScene) count(t *testing.T, table, cond string, args ...any) int {
	t.Helper()
	return s.v2wCount(t, `SELECT count(*) FROM `+s.v2wTable(table)+` WHERE `+cond, args...)
}

func (s *hrtScene) head(t *testing.T) (floor int64) {
	t.Helper()
	noErr(t, "head", s.admin.QueryRow(`SELECT history_floor FROM `+s.v2wTable("head")).Scan(&floor))
	return floor
}

var hrtAges = []int{100, 90, 60, 20, 10, 1}

// [REQ-1460]
func TestHrtARoundDeletesTheHistoryOlderThanThePeriodAndKeepsTheRest(t *testing.T) {
	s := hrtSceneOf(t, hrtAges...)
	s.release(t)
	floor := s.seqs[2] // the changes 0 to 2 are older than 30 days, the change 3 is not
	oldHist, newHist := s.count(t, "object_hist", "seq_to <= $1", floor), s.count(t, "object_hist", "seq_to > $1", floor)
	oldEntries, newEntries := s.count(t, "change_entry", "change_seq <= $1", floor), s.count(t, "change_entry", "change_seq > $1", floor)
	oldBatches, newBatches := s.count(t, "change_batch", "change_seq <= $1", floor), s.count(t, "change_batch", "change_seq > $1", floor)
	if oldHist == 0 || newHist == 0 || oldEntries == 0 || newEntries == 0 || oldBatches == 0 || newBatches == 0 {
		t.Fatalf("the scene has nothing on one side of the floor: hist %d/%d entries %d/%d batches %d/%d", oldHist, newHist, oldEntries, newEntries, oldBatches, newBatches)
	}
	res := s.prune(t, PrunePolicy{History: 30 * hrtDay})
	if !res.Raised || res.History != floor || res.More || res.Waited {
		t.Fatalf("the round: %+v, wanted the floor %d", res, floor)
	}
	if got := s.head(t); got != floor {
		t.Fatalf("the head says the floor is %d, wanted %d", got, floor)
	}
	if res.Removed["object_hist"] != int64(oldHist) || res.Removed["change_entry"] != int64(oldEntries) || res.Removed["change_batch"] != int64(oldBatches) {
		t.Errorf("the round says it removed %v, wanted hist %d entries %d batches %d", res.Removed, oldHist, oldEntries, oldBatches)
	}
	for table, want := range map[string][2]int{"object_hist": {oldHist, newHist}, "change_entry": {oldEntries, newEntries}, "change_batch": {oldBatches, newBatches}} {
		col := "seq_to"
		if table != "object_hist" {
			col = "change_seq"
		}
		if gone, kept := s.count(t, table, col+" <= $1", floor), s.count(t, table, col+" > $1", floor); gone != 0 || kept != want[1] {
			t.Errorf("%s: %d rows are left under the floor and %d above it, wanted 0 and %d", table, gone, kept, want[1])
		}
	}
	again := s.prune(t, PrunePolicy{History: 30 * hrtDay})
	if again.Raised || again.Total() != 0 {
		t.Errorf("a second round does the same again: %+v", again)
	}
}

// [REQ-1462]
func TestHrtAReadUnderTheFloorIsRefusedWithTheOldestReadablePointAndTheFloorItselfIsRead(t *testing.T) {
	s := hrtSealedSceneOf(t, []int{1, 4}, hrtAges...)
	early, err := s.st.Versions(s.ctx, s.kg.ID)
	noErr(t, "versions", err)
	s.release(t)
	floor := s.seqs[2]
	s.prune(t, PrunePolicy{History: 30 * hrtDay})
	if len(early) != 2 || early[0].SealedSeq != s.seqs[1] || early[1].SealedSeq < floor {
		t.Fatalf("the versions of the scene are %+v, one under the floor %d and one above it are wanted", early, floor)
	}
	if _, err := s.st.Snapshot(s.ctx, graph.ReadPoint{KG: s.kg.ID, Kind: graph.ReadSeq, Seq: floor}); err != nil {
		t.Errorf("the floor itself cannot be read: %v", err)
	}
	for _, point := range []graph.ReadPoint{{KG: s.kg.ID, Kind: graph.ReadSeq, Seq: floor - 1}, {KG: s.kg.ID, Kind: graph.ReadVersion, Version: early[0].ID}} {
		_, err := s.st.Snapshot(s.ctx, point)
		gone, ok := graph.HistoryGoneOf(err)
		if !ok {
			t.Fatalf("a read of %+v under the floor: %v", point, err)
		}
		wantAt := hrtNow.Add(-60 * hrtDay)
		if gone.Floor != floor || !gone.FloorAt.Equal(wantAt) || gone.Requested == "" {
			t.Errorf("the refusal of %+v says %+v, wanted the floor %d at %s", point, gone, floor, wantAt)
		}
	}
	b, err := s.st.HistoryBounds(s.ctx, s.kg.ID)
	noErr(t, "bounds", err)
	if b.Floor != floor || b.FeedFloor != floor || !b.FloorAt.Equal(hrtNow.Add(-60*hrtDay)) {
		t.Errorf("the bounds: %+v", b)
	}
}

// [REQ-1461] [REQ-1465]
func TestHrtTheFloorOfTheLightChangesMovesOnItsOwnAndTheFeedsRefuseUnderTheirFloor(t *testing.T) {
	r := v2wRigOf(t, graph.Options{})
	s := &hrtScene{v2wRig: r}
	srv := r.fx.ServerID("SN-000000")
	r.v2wApply(t, r.fx.World(1, 1, 2))
	s.seqs = append(s.seqs, r.hrtHeadSeq(t))
	for i, state := range []string{"off", "on", "off"} { // three changes of a value alone: light changes and no object or link
		r.v2wApply(t, graph.Batch{Volatile: []graph.VolatileWrite{r.fx.Power(srv, state, fmt.Sprintf("2030-01-01T00:00:0%dZ", i+1))}})
		s.seqs = append(s.seqs, r.hrtHeadSeq(t))
	}
	r.v2wApply(t, graph.Batch{Objects: []graph.ObjectUpsert{r.fx.Server("SN-000000", "M2")}})
	s.seqs = append(s.seqs, r.hrtHeadSeq(t))
	for k := 1; k < len(s.seqs); k++ {
		if s.seqs[k] <= s.seqs[k-1] {
			t.Fatalf("the change %d is at %d, the one before it at %d", k, s.seqs[k], s.seqs[k-1])
		}
	}
	s.age(t, []int{100, 50, 10, 3, 1})
	s.release(t)
	light := s.seqs[2] // the changes 0 to 2 are older than 7 days
	oldLight, newLight := s.count(t, "light_change", "change_seq <= $1", light), s.count(t, "light_change", "change_seq > $1", light)
	valueBatches := s.count(t, "change_batch", "change_seq <= $1 AND objects = 0 AND links = 0", light)
	hist := s.count(t, "object_hist", "true")
	if oldLight == 0 || newLight == 0 || valueBatches == 0 {
		t.Fatalf("the scene has no light changes on one side of the floor: %d %d %d", oldLight, newLight, valueBatches)
	}
	res := s.prune(t, PrunePolicy{Light: 7 * hrtDay})
	if res.Light != light || res.History != 0 || !res.Raised {
		t.Fatalf("the round: %+v, wanted the light floor %d and the history floor 0", res, light)
	}
	if got := s.count(t, "light_change", "change_seq <= $1", light); got != 0 {
		t.Errorf("%d light changes are left under the floor", got)
	}
	if got := s.count(t, "light_change", "change_seq > $1", light); got != newLight {
		t.Errorf("%d light changes are left above the floor, wanted %d", got, newLight)
	}
	if got := s.count(t, "change_batch", "change_seq <= $1 AND objects = 0 AND links = 0", light); got != 0 {
		t.Errorf("%d batches of values alone are left under the floor", got)
	}
	if got := s.count(t, "change_batch", "objects > 0"); got == 0 {
		t.Error("the batches that changed objects went with the light changes")
	}
	if got := s.count(t, "object_hist", "true"); got != hist || s.head(t) != 0 {
		t.Errorf("the history was touched by the round of the light changes: %d rows of %d, the floor %d", got, hist, s.head(t))
	}
	// the feeds: a follower at or above the floor goes on, one under it is told
	if _, err := s.st.LightChanges(s.ctx, s.kg.ID, light, 100); err != nil {
		t.Errorf("a feed at the floor: %v", err)
	}
	for name, read := range map[string]func(after int64) error{
		"light":   func(after int64) error { _, err := s.st.LightChanges(s.ctx, s.kg.ID, after, 100); return err },
		"applied": func(after int64) error { _, err := s.st.AppliedChanges(s.ctx, s.kg.ID, after, 100); return err },
	} {
		err := read(light - 1)
		if gone, ok := graph.HistoryGoneOf(err); !ok || gone.Floor != light {
			t.Errorf("the %s feed under the floor: %v", name, err)
		}
		if name == "applied" {
			if err := read(light); err != nil {
				t.Errorf("the applied feed at the floor: %v", err)
			}
		}
	}
	b, err := s.st.HistoryBounds(s.ctx, s.kg.ID)
	noErr(t, "bounds", err)
	if b.Floor != 0 || b.FeedFloor != light {
		t.Errorf("the bounds after the round of the light changes: %+v", b)
	}
	// the round of the history is on its own: it goes by its own period and leaves the other floor where it is. The batches of the changes of values alone under the
	// floor of the light changes are gone, so the last change that is there and old is the first one (the world), and the changes of values are not taken for old ones.
	res = s.prune(t, PrunePolicy{History: 30 * hrtDay})
	if res.History != s.seqs[0] || res.Light != light {
		t.Errorf("the round of the history: %+v, wanted the floors %d and %d", res, s.seqs[0], light)
	}
	// a period of 0 keeps everything for ever, and a floor never goes down
	if res = s.prune(t, PrunePolicy{}); res.Raised || res.Total() != 0 || res.History != s.seqs[0] || res.Light != light {
		t.Errorf("a round with no period: %+v", res)
	}
}

// [REQ-1464]
func TestHrtARestoreUnderTheFloorIsRefusedAndOneAtTheFloorIsDone(t *testing.T) {
	s := hrtSceneOf(t, hrtAges...)
	floor := s.seqs[2]
	s.prune(t, PrunePolicy{History: 30 * hrtDay})
	_, err := s.app.Restore(s.ctx, s.kg.ID, floor-1)
	if _, ok := graph.HistoryGoneOf(err); !ok {
		t.Fatalf("a restore under the floor: %v", err)
	}
	if _, err = s.app.Restore(s.ctx, s.kg.ID, floor); err != nil {
		t.Fatalf("a restore to the floor: %v", err)
	}
	if got := s.hrtHeadSeq(t); got != floor {
		t.Errorf("the KG is at %d after the restore, wanted %d", got, floor)
	}
}

// [REQ-1468]
func TestHrtARoundThatStopsAtItsLimitIsTakenUpByTheNextOne(t *testing.T) {
	s := hrtSceneOf(t, hrtAges...)
	s.release(t)
	floor := s.seqs[2]
	oldHist, oldEntries := s.count(t, "object_hist", "seq_to <= $1", floor), s.count(t, "change_entry", "change_seq <= $1", floor)
	if oldHist < 2 {
		t.Fatalf("the scene has %d rows to delete, it needs two or more", oldHist)
	}
	pol := PrunePolicy{History: 30 * hrtDay, Batch: 1, Batches: 1}
	first := s.prune(t, pol)
	if !first.More || first.Removed["object_hist"] != 1 {
		t.Fatalf("the first round: %+v, wanted one row of history deleted and more to do", first)
	}
	var hist, entries int64 = first.Removed["object_hist"], first.Removed["change_entry"]
	for rounds := 0; rounds < 100; rounds++ {
		next := s.prune(t, pol)
		hist, entries = hist+next.Removed["object_hist"], entries+next.Removed["change_entry"]
		if !next.More {
			break
		}
	}
	if hist != int64(oldHist) || entries != int64(oldEntries) {
		t.Errorf("the rounds deleted %d rows of history and %d entries, wanted %d and %d", hist, entries, oldHist, oldEntries)
	}
	if got := s.count(t, "object_hist", "seq_to <= $1", floor); got != 0 {
		t.Errorf("%d rows are left under the floor", got)
	}
	if done := s.prune(t, pol); done.More || done.Total() != 0 {
		t.Errorf("a round after the last: %+v", done)
	}
	// a round that is stopped by its context deletes what it had done and the next one finishes: nothing is left twice
	ctx, stop := context.WithCancel(s.ctx)
	stop()
	if _, err := s.st.PruneHistory(ctx, s.kg.ID, pol, hrtNow); err == nil {
		t.Error("a round with a stopped context says it went well")
	}
}

// [REQ-1466]
func TestHrtNoFloorMovesWhileALeaseAnApplyOrARestoreIsInTheWay(t *testing.T) {
	s := hrtSceneOf(t, hrtAges...)
	pol := PrunePolicy{History: 30 * hrtDay}
	// the lease of the rig is alive at the time of its clock: the changes are made older than the period at that time
	v2rExec(t, s.admin, `UPDATE `+s.v2wTable("change_batch")+` SET applied_at = applied_at - interval '200 days'`)
	res, err := s.st.PruneHistory(s.ctx, s.kg.ID, pol, s.clock.Now())
	noErr(t, "round under a lease", err)
	if !res.Waited || res.Raised || s.head(t) != 0 || res.Total() != 0 {
		t.Fatalf("a round under a live lease: %+v, floor %d", res, s.head(t))
	}
	s.release(t)
	for name, set := range map[string]string{"an open apply": `apply_id = 'chunked'`, "a restore": `work = 'restoring'`} {
		v2rExec(t, s.admin, `UPDATE `+s.v2wTable("head")+` SET `+set)
		res = s.prune(t, pol)
		if !res.Waited || res.Raised || s.head(t) != 0 || res.Total() != 0 {
			t.Fatalf("a round with %s: %+v, floor %d", name, res, s.head(t))
		}
		v2rExec(t, s.admin, `UPDATE `+s.v2wTable("head")+` SET apply_id = '', work = ''`)
	}
	if res = s.prune(t, pol); !res.Raised || res.Waited {
		t.Errorf("a round when nothing is in the way: %+v", res)
	}
}

// [REQ-1469]
func TestHrtWhatARoundDidIsKeptAndAFailedRoundSaysWhy(t *testing.T) {
	s := hrtSceneOf(t, hrtAges...)
	s.release(t)
	res := s.prune(t, PrunePolicy{History: 30 * hrtDay})
	rows := s.retention(t)
	if rows.HistoryFloor != res.History || rows.RemovedTotal != res.Total() || rows.LastOKAt.IsZero() || rows.LastError != "" || rows.Removed["object_hist"] != res.Removed["object_hist"] ||
		!rows.HistoryFloorAt.Equal(hrtNow.Add(-60*hrtDay)) {
		t.Fatalf("what the round kept: %+v after %+v", rows, res)
	}
	// a round that fails: the rows to delete are there and the database refuses the delete
	s.age(t, []int{100, 90, 60, 50, 10, 1})
	refuse := pgschema.Qualified(s.a.rec.Schema(), "hrt_refuse")
	v2rExec(t, s.admin, `CREATE FUNCTION `+refuse+`() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'no deleting today'; END $$`)
	v2rExec(t, s.admin, `CREATE TRIGGER hrt_refuse BEFORE DELETE ON `+s.v2wTable("object_hist")+` FOR EACH ROW EXECUTE FUNCTION `+refuse+`()`)
	_, err := s.st.PruneHistory(s.ctx, s.kg.ID, PrunePolicy{History: 30 * hrtDay}, hrtNow)
	if err == nil {
		t.Fatal("a round that the database refuses went well")
	}
	failed := s.retention(t)
	if failed.LastError == "" || len(failed.LastError) > causeLimit || failed.RemovedTotal != rows.RemovedTotal || failed.LastOKAt.Before(rows.LastOKAt) {
		t.Errorf("what the failed round kept: %+v", failed)
	}
	if failed.HistoryFloor <= rows.HistoryFloor {
		t.Errorf("the floor of the failed round is %d, it was raised before the delete failed", failed.HistoryFloor)
	}
	v2rExec(t, s.admin, `DROP TRIGGER hrt_refuse ON `+s.v2wTable("object_hist"))
	if again := s.prune(t, PrunePolicy{History: 30 * hrtDay}); again.Total() == 0 {
		t.Errorf("the round after the failure deletes nothing: %+v", again)
	}
	if got := s.retention(t); got.LastError != "" {
		t.Errorf("the error stays after a round that went well: %q", got.LastError)
	}
}

// retention reads what the retention says of the KG of the scene.
func (s *hrtScene) retention(t *testing.T) KGRetention {
	t.Helper()
	all, err := s.st.Retention(s.ctx)
	noErr(t, "retention", err)
	for _, k := range all {
		if k.KG == s.kg.ID {
			return k
		}
	}
	t.Fatalf("the KG is not in %+v", all)
	return KGRetention{}
}
