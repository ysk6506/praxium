package pgingestmake

import (
	"context"
	"fmt"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/model"
	"github.com/ysk6506/praxium/backend/internal/pgingestrig"
	"strings"
	"testing"
	"time"
)

// idnShuffled is a chain of n records (each shares its serial with the record before it and its uuid with the one after it) whose
// natural keys are a random permutation of the places in the chain, in a shuffled row order. The numbers of the pairs follow the natural
// keys, so they are not the order of the chain either (ADR-0116). It is the same for the same seed (a step of a linear congruential
// generator for each swap).
func idnShuffled(n int, seed int64) []string {
	x := uint64(seed)*2862933555777941757 + 3037000493
	swap := func(i int) int {
		x = x*6364136223846793005 + 1442695040888963407
		return int((x >> 33) % uint64(i+1))
	}
	names := make([]int, n)
	for i := range names {
		names[i] = i
	}
	for i := n - 1; i > 0; i-- {
		j := swap(i)
		names[i], names[j] = names[j], names[i]
	}
	rows := make([]string, n)
	for i := range rows {
		rows[i] = fmt.Sprintf("c%06d,csn%d,Zorvane,cu%d", names[i], i/2, (i+1)/2)
	}
	for i := n - 1; i > 0; i-- {
		j := swap(i)
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows
}

// [REQ-882]
func TestIdnAChainOfRecordsInAnyOrderIsOneObjectWhenTheTurnsEndBeforeItsEndAndGoEndsTheSearchAndNothingIsLeftWhenItCannotHoldIt(t *testing.T) {
	// the numbers of the pairs are not the order of the chain, so the turns of the default do not end a chain of 400 records: Go ends it
	// (a chain of 6,000 records takes Go eleven pages and about seventeen seconds, more than this test may take, so it is not here)
	for _, tc := range []struct {
		n, turns, settle int
		whole            bool
	}{{400, 0, 0, true}, {1600, 0, 0, true}, {400, 2, 0, true}, {400, 2, 1, false}} {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
		pages := 0
		s.E.St.IdentSeen = idnfCount("read the pairs of the groups that are not whole", &pages)
		_, counts := pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(idnShuffled(tc.n, int64(tc.n))...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 1000, Size: 500, Turns: tc.turns, Rounds: 0, Settle: tc.settle})
		s.E.St.IdentSeen = nil
		objs := idnObjectsOf(s, t)
		t.Logf("a chain of %d records, turns %d, Go holds %d pairs: %d objects, %d turns, Go read %d pages, %+v", tc.n, tc.turns, tc.settle, len(objs), idnTurns(s, t), pages, counts)
		if pages == 0 {
			t.Errorf("%+v: Go read no page: the turns ended the chain, which the test is not about", tc)
		}
		if tc.whole && (len(objs) != 1 || counts.NewObjects != 1 || counts.Unsettled != 0 || counts.Unresolved != 0) {
			t.Errorf("%+v: a chain of %d records is %d objects", tc, tc.n, len(objs))
		}
		if !tc.whole && (len(objs) != 0 || counts.Unsettled != tc.n || counts.Unresolved != tc.n) {
			t.Errorf("%+v: %d objects, %+v: Go could not hold the chain, so it is left, counted", tc, len(objs), counts)
		}
	}
}

// idnSettleCut gives the port to the run until it has done n calls, the reads and the writes of Go included, and then fails as a
// server that dies does. It says which call it failed, and lists every call the cut counts: the ones of idnCut it does not name (the
// keys made again, the answers) are in the list too, so that the place of a call in the list is the n that stops the run there
// (ADR-0116).
type idnSettleCut struct {
	idnCut
	died  *string
	calls *[]string
	begun bool
	last  int
}

func (c *idnSettleCut) fail(what string) error {
	if !c.begun {
		c.begun, c.last = true, c.left
	}
	for ; c.last > c.left; c.last-- {
		*c.calls = append(*c.calls, "rebuilt or answers")
	}
	*c.calls = append(*c.calls, what)
	err := c.idnTick()
	c.last = c.left
	if err != nil {
		*c.died = what
		return err
	}
	return nil
}

func (c *idnSettleCut) IdentifyStep(ctx context.Context, l ingest.RunLease) error {
	if err := c.fail("step"); err != nil {
		return err
	}
	return c.Identifier.IdentifyStep(ctx, l)
}

func (c *idnSettleCut) SettleRead(ctx context.Context, l ingest.RunLease, after int64) (ingest.SettlePage, error) {
	if err := c.fail("settle read"); err != nil {
		return ingest.SettlePage{}, err
	}
	return c.Identifier.SettleRead(ctx, l, after)
}

func (c *idnSettleCut) PutSettled(ctx context.Context, l ingest.RunLease, rows []ingest.SettledPair, end ingest.SettleEnd) error {
	if err := c.fail("settle write"); err != nil {
		return err
	}
	return c.Identifier.PutSettled(ctx, l, rows, end)
}

// [REQ-883]
func TestIdnARunThatStopsWhileGoEndsTheSearchForTheGroupsGoesOnAndMakesWhatARunThatDoesNotStopMakes(t *testing.T) {
	texts := pgingestrig.IdnServers(idnShuffled(300, 7)...)
	var calls []string
	run := func(cut int) (*pgingestrig.RdfSetup, string) {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
		l := s.E.Open(t, s.Kg, s.Plan.Source.ID, "server-a")
		if _, err := s.E.St.Receive(s.E.Ctx, l, ingest.Intake{Reader: texts, Plan: s.Plan, Options: ingest.PageOptions{MaxRows: 100}}); err != nil {
			t.Fatal(err)
		}
		if _, err := ingest.RunRawDiff(s.E.Ctx, s.E.St, l, s.RdfStart(pgingestrig.RdfT0, 100)); err != nil {
			t.Fatal(err)
		}
		keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
		start := pgingestrig.IdnStart(s, 100, 1)
		start.Turns, start.SettlePut = 2, 100
		died := ""
		if cut >= 0 {
			port := &idnSettleCut{idnCut: idnCut{Identifier: s.E.St, left: cut}, died: &died, calls: &calls}
			if _, err := ingest.RunIdentify(s.E.Ctx, port, l, start, keys); err == nil || err.Error() != idnDied.Error() {
				t.Fatalf("cut %d: %v", cut, err)
			}
			s.E.Expire(t, l.No)
			l2, err := s.E.St.AcquireRun(s.E.Ctx, l.No, "server-b", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			l = l2
		}
		if _, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, start, keys); err != nil {
			t.Fatalf("cut %d: %v", cut, err)
		}
		return s, died
	}
	// the whole run, once, through the port that counts: which of its calls are the reads and the writes of Go
	whole := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
	{
		l := whole.E.Open(t, whole.Kg, whole.Plan.Source.ID, "server-a")
		if _, err := whole.E.St.Receive(whole.E.Ctx, l, ingest.Intake{Reader: texts, Plan: whole.Plan, Options: ingest.PageOptions{MaxRows: 100}}); err != nil {
			t.Fatal(err)
		}
		if _, err := ingest.RunRawDiff(whole.E.Ctx, whole.E.St, l, whole.RdfStart(pgingestrig.RdfT0, 100)); err != nil {
			t.Fatal(err)
		}
		// Go reads the chain in pages of 100 pairs and writes its labels in pages of 100, so a cut falls between two reads and between two
		// writes
		start := pgingestrig.IdnStart(whole, 100, 1)
		start.Turns, start.SettlePut = 2, 100
		died := ""
		port := &idnSettleCut{idnCut: idnCut{Identifier: whole.E.St, left: 1 << 30}, died: &died, calls: &calls}
		if _, err := ingest.RunIdentify(whole.E.Ctx, port, l, start, ingest.NewPlanKeys(map[int64]*ingest.Plan{whole.Ref.SrcNo: whole.Plan})); err != nil {
			t.Fatal(err)
		}
	}
	want := idnState(whole, t)
	if n := len(idnObjectsOf(whole, t)); n != 1 {
		t.Fatalf("%d objects", n)
	}
	var cuts []int
	for i, c := range calls {
		if strings.HasPrefix(c, "settle") && (len(cuts) == 0 || cuts[len(cuts)-1] < i) {
			cuts = append(cuts, i, i+1)
		} else if strings.HasPrefix(c, "settle") {
			cuts = append(cuts, i+1)
		}
	}
	if len(cuts) == 0 {
		t.Fatalf("Go did not end the search: %v", calls)
	}
	deaths := map[string]int{}
	for _, cut := range cuts {
		s, died := run(cut)
		deaths[died]++
		if got := idnState(s, t); got != want {
			t.Errorf("cut %d (%s): the run made\n%s\nand the whole one\n%s", cut, died, got, want)
		}
	}
	// the cuts fall on every read and every write of Go: at least two of each, so a run is taken over between two pages of both
	if deaths["settle read"] < 2 || deaths["settle write"] < 2 {
		t.Errorf("the cuts stopped the run at %v: not between the pages of Go", deaths)
	}
}

// idnPlacesTexts is the places the next tests give the identification, with the other datasets empty.
func idnPlacesTexts(rows ...string) pgingestrig.PgiTexts { return idnPlaces(rows...) }

// [REQ-882]
func TestIdnAChainThatIsLeftAndARecordOfALaterRoundThatSharesAKeyWithItAreLeftTogetherAndThenMadeOneObject(t *testing.T) {
	s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.PgiSourceJSON, pgingestrig.IdnMapping))
	first := []string{"a0,S,B,F,R1,rkA,tA", "k0,S,B,F,R9,rkK,tK"}
	l1, _ := pgingestrig.IdnPipelineWith(s, t, idnPlacesTexts(first...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 2, Size: 0, Turns: 0, Rounds: 0, Settle: 0})
	pgingestrig.IdnApply(s, t)
	s.RdfSettle(t, l1)
	// a chain of racks in a room there is, which the run leaves (a turn, and Go holds one pair), one of the tags of which is a tag of a
	// rack there is; and a rack in a room that is new, which is ready in a later round and has the last tag of the chain
	second := append([]string{}, first...)
	for i := 0; i < 12; i++ {
		tag := fmt.Sprintf("t%d", i/2)
		if i/2 == 2 {
			tag = "tK"
		}
		second = append(second, fmt.Sprintf("c%02d,S,B,F,R1,n%d,%s", i, (i+1)/2, tag))
	}
	second = append(second, "q0,S,B,F,RN,nq,t5")
	l2, counts2 := pgingestrig.IdnPipelineWith(s, t, idnPlacesTexts(second...), pgingestrig.RdfT0.Add(time.Hour), pgingestrig.IdnLimits{PageRows: 2, Size: 0, Turns: 1, Rounds: 0, Settle: 1})
	if counts2.Unsettled == 0 {
		t.Fatalf("the limited run left nothing: %+v", counts2)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem WHERE kind = 'identity_conflict'`, s.Ref.KGNo)); n != 0 {
		t.Errorf("%d conflicts in the limited run: what shares a key with what is left is left", n)
	}
	for _, b := range pgingestrig.IdnBounds(s, t) {
		if b.Feed == 4 && (strings.HasPrefix(b.Key, "c") || b.Key == "q0") {
			t.Errorf("%+v: bound in the run that left its group", b)
		}
	}
	pgingestrig.IdnApply(s, t)
	s.RdfSettle(t, l2)
	_, counts3 := pgingestrig.IdnPipelineWith(s, t, idnPlacesTexts(second...), pgingestrig.RdfT0.Add(2*time.Hour), pgingestrig.IdnLimits{PageRows: 2, Size: 0, Turns: 0, Rounds: 0, Settle: 0})
	refs := map[string]bool{}
	for _, b := range pgingestrig.IdnBounds(s, t) {
		if b.Feed == 4 && (strings.HasPrefix(b.Key, "c") || b.Key == "q0" || b.Key == "k0") {
			refs[b.Ref] = true
		}
	}
	if len(refs) != 1 || counts3.Unsettled != 0 {
		t.Errorf("the chain, the rack that shares a tag with it and the rack that has the tag are in %d objects: %v, %+v", len(refs), refs, counts3)
	}
	if n := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem WHERE kind = 'identity_conflict'`, s.Ref.KGNo)); n != 0 {
		t.Errorf("%d conflicts in the run that ends the search", n)
	}
}

// [REQ-883]
func TestIdnTheLabelsOfTheTurnsBeforeTheLastTwoAreTakenAwayAndTheRowsOfThemAreAtMostTwoForEachPair(t *testing.T) {
	for _, turns := range []int{0, 3} {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, pgingestrig.IdnServerSource, pgingestrig.IdnServerMapping))
		pgingestrig.IdnPipelineWith(s, t, pgingestrig.IdnServers(idnShuffled(1600, 5)...), pgingestrig.RdfT0, pgingestrig.IdnLimits{PageRows: 1000, Size: 500, Turns: turns, Rounds: 0, Settle: 0})
		k := s.Ref.KGNo
		pairs := s.E.Count(t, fmt.Sprintf(`SELECT count(DISTINCT pid) FROM "s_%d".calc_label`, k))
		rows := s.E.Count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_label`, k))
		t.Logf("turns %d: %d turns, %d pairs, %d label rows", turns, idnTurns(s, t), pairs, rows)
		if idnTurns(s, t) < 4 {
			t.Errorf("%d turns: too few for the test to say anything", idnTurns(s, t))
		}
		if rows > 2*pairs {
			t.Errorf("%d rows of labels for %d pairs", rows, pairs)
		}
	}
}

// idnX is the records of a server, an interface of it and a transceiver of the interface, each with a context key (the transceiver has
// no key but the interface it is in).
const idnXSource = `{"id":"src_x","name":"x","adapter":"file","datasets":[
 {"id":"ds_x","parser":"csv","natural_key":["row_id"],"columns":[{"name":"row_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"ifname"},{"name":"xname"}]}]}`

const idnXParent = `{"context":"PART_OF","parent":{"object_type":"NetworkDevice","identity":{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}]}}}`

const idnXMapping = `{"feeds":[
 {"id":"f_srv","dataset":"ds_x","object_type":"NetworkDevice","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"serial"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_if","dataset":"ds_x","object_type":"Interface","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"ifname"}],
  "identity":[{"components":[` + idnXParent + `,{"property":"name","column":"ifname"}],"priority":1}]},
 {"id":"f_x","dataset":"ds_x","object_type":"Transceiver","creates_objects":true,"basis":"observed","attributes":[{"attribute":"name","column":"xname"}],
  "identity":[{"components":[{"context":"PART_OF","parent":{"object_type":"Interface","identity":{"components":[` + idnXParent + `,{"property":"name","column":"ifname"}]}}}],"priority":1}]}]}`

// [REQ-880]
func TestIdnTheRecordThatNamesTheObjectOfAGroupIsTheOneThatHasANameWhateverTheKeysOfTheOthersAndTheOrderOfTheRows(t *testing.T) {
	rows := []string{"0,sn1,Zorvane,eth0,", "1,sn1,Zorvane,eth0,SFP-A", "2,sn1,Zorvane,eth0,", "3,sn1,Zorvane,eth0,SFP-B"}
	var want string
	for n, p := range [][]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {1, 3, 0, 2}} {
		s := pgingestrig.RdfNew(t, pgingestrig.PgiPlan(t, idnXSource, idnXMapping))
		var order []string
		for _, i := range p {
			order = append(order, rows[i])
		}
		l := idnReceivedAt(s, t, pgingestrig.PgiTexts{"ds_x": "row_id,serial,manufacturer,ifname,xname\n" + pgingestrig.IdnJoin(order...)})
		keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.Ref.SrcNo: s.Plan})
		counts, err := ingest.RunIdentify(s.E.Ctx, s.E.St, l, pgingestrig.IdnStart(s, 2, 1), keys)
		if err != nil {
			t.Fatal(err)
		}
		if counts.NewObjects != 3 {
			t.Errorf("order %v makes %d objects, want the server, its interface and its transceiver: %+v", p, counts.NewObjects, counts)
		}
		got := idnState(s, t)
		if n == 0 {
			want = got
		} else if got != want {
			t.Errorf("order %v makes\n%s\nthe first order\n%s", p, got, want)
		}
	}
}

// [REQ-885]
// The code that was there does not read a key that is a place in a context (a feed that has one is not compiled by it), so no group
// whose witness is chosen among records of such a key is held to it: the ADR says so.
func TestIdnTheOldPipelineDoesNotCompileTheMappingOfTheKeysOfAContextThatTheWitnessIsChosenFor(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseSource(strings.NewReader(idnXSource))
	if err != nil {
		t.Fatal(err)
	}
	mp, err := ingest.ParseMapping(strings.NewReader(idnXMapping))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.Compile(reg, src, mp); err == nil {
		t.Error("the old compile reads the keys of a context: the witness can be held to the old pipeline")
	}
}
