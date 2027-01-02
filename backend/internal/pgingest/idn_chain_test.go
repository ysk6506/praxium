package pgingest

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// idnPipelineWith is idnPipeline with the size of the pages the receiving cuts and the limits of the identification given (0 is the
// default of each).
func idnPipelineWith(s *rdfSetup, t *testing.T, texts pgiTexts, at time.Time, pageRows, size, turns, rounds, settle int) (ingest.RunLease, ingest.IdentifyCounts) {
	t.Helper()
	l := s.e.open(t, s.kg, s.plan.Source.ID, "server-a")
	if _, err := s.e.st.Receive(s.e.ctx, l, ingest.Intake{Reader: texts, Plan: s.plan, Options: ingest.PageOptions{MaxRows: pageRows}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.e.ctx, s.e.st, l, s.rdfStart(at, size)); err != nil {
		t.Fatal(err)
	}
	keys := ingest.NewPlanKeys(map[int64]*ingest.Plan{s.ref.SrcNo: s.plan})
	start := idnStart(s, size, 1)
	start.Turns, start.Rounds, start.SettleMax = turns, rounds, settle
	counts, err := ingest.RunIdentify(s.e.ctx, s.e.st, l, start, keys)
	if err != nil {
		t.Fatal(err)
	}
	return l, counts
}

// The chains of the tests of the search for the groups are of weak keys: two values of a strong key are two things, whatever else two records share, so a chain of serial
// numbers and uuids is not one object (ADR-0266 decision 2.4). idnChainMapping reads the columns serial and uuid as the address of the management controller and the id
// of its system, and idnChainServers writes each serial number as an address.
var idnChainMapping = strings.Replace(idnServerMapping, `"identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2}]`, `"identity":[{"scheme":"bmc_mac","column":"serial","priority":1},{"scheme":"redfish_system_id","column":"uuid","priority":2}]`, 1)

func idnChainServers(rows ...string) pgiTexts {
	out := make([]string, len(rows))
	for i, row := range rows {
		cells := strings.Split(row, ",")
		h := fnv.New32a()
		_, _ = h.Write([]byte(cells[1]))
		n := h.Sum32()
		cells[1] = fmt.Sprintf("02:00:%02x:%02x:%02x:%02x", byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		out[i] = strings.Join(cells, ",")
	}
	return idnServers(out...)
}

// idnChain is n records that share a key one after another: the record i has its serial in common with the record before it and its
// uuid with the one after it. The records are named so that the smallest names are at the ends and in the middle, which is where the
// smallest label of a group starts from.
func idnChain(prefix string, n, valley int) []string {
	rank := func(i int) int {
		switch i {
		case 0:
			return 0
		case valley:
			return 1
		}
		return 100 + i
	}
	rows := make([]string, n)
	for i := 0; i < n; i++ {
		rows[i] = fmt.Sprintf("%s%03d,%ssn%d,Zorvane,%su%d", prefix, rank(i), prefix, i/2, prefix, (i+1)/2)
	}
	return rows
}

// idnObjectsOf is how many records each object of the run has, by the objects' ids.
func idnObjectsOf(s *rdfSetup, t *testing.T) map[string][]string {
	t.Helper()
	out := map[string][]string{}
	for _, b := range idnBounds(s, t) {
		out[b.Ref] = append(out[b.Ref], b.Key)
	}
	for _, keys := range out {
		sort.Strings(keys)
	}
	return out
}

// idnTurns is the most turns the search for the groups took in any round.
func idnTurns(s *rdfSetup, t *testing.T) int {
	t.Helper()
	return s.e.count(t, fmt.Sprintf(`SELECT coalesce(max(iter), 0) FROM "s_%d".calc_label`, s.ref.KGNo))
}

// [REQ-882]
func TestIdnAChainOfRecordsLongerThanTheTurnsOfTheDefaultIsOneObjectAndTheTurnsItTakesGrowMoreSlowlyThanItsLength(t *testing.T) {
	turns := map[int]int{}
	for _, n := range []int{27, 110, 440} {
		s := rdfNew(t, pgiPlan(t, idnServerSource, idnChainMapping))
		_, counts := idnPipelineWith(s, t, idnChainServers(idnChain("r", n, n/2)...), rdfT0, 2, 0, 0, 0, 0)
		objs := idnObjectsOf(s, t)
		if len(objs) != 1 || counts.NewObjects != 1 || counts.Unsettled != 0 || counts.Unresolved != 0 {
			t.Fatalf("a chain of %d records is %d objects: %+v", n, len(objs), counts)
		}
		turns[n] = idnTurns(s, t)
	}
	t.Logf("turns by the length of the chain: %v", turns)
	// a chain is followed by jumps: four times the records are a few turns more, not four times the turns
	if turns[110] > 14 || turns[440] > turns[110]+4 {
		t.Errorf("the turns grow with the length of the chain: %v", turns)
	}
}

// [REQ-882]
func TestIdnARoundWhoseSearchIsStoppedByItsLimitBindsNoGroupThatIsNotWholeAndLeavesTheRecordsOfItUnresolvedAndCounted(t *testing.T) {
	s := rdfNew(t, pgiPlan(t, idnServerSource, idnChainMapping))
	// a chain of 60 records, which two turns do not follow to its end (and Go is let hold one pair, so it does not end it either), and three records that share their keys, which they do
	rows := append(idnChain("c", 60, 30), "s1,snS1,Zorvane,uS1", "s2,snS1,Zorvane,uS2", "s3,snS3,Zorvane,uS2")
	_, counts := idnPipelineWith(s, t, idnChainServers(rows...), rdfT0, 2, 0, 2, 0, 1)
	objs := idnObjectsOf(s, t)
	if counts.Unsettled != 60 || counts.Unresolved != 60 || counts.NewObjects != 1 || len(objs) != 1 {
		t.Fatalf("%+v, %d objects: %v", counts, len(objs), objs)
	}
	for _, keys := range objs {
		if fmt.Sprint(keys) != "[s1 s2 s3]" {
			t.Errorf("the only object is of %v", keys)
		}
	}
	// no record of the chain is in an object, and none of the pairs is bound to a group that was a piece
	for _, b := range idnBounds(s, t) {
		if b.Key[0] == 'c' {
			t.Errorf("%+v", b)
		}
	}
	if n := s.e.count(t, fmt.Sprintf(`SELECT count(*) FROM "s_%d".calc_problem WHERE kind = 'identity_conflict'`, s.ref.KGNo)); n != 0 {
		t.Errorf("%d problems of conflict: the records were left, no record conflicts", n)
	}
}

// [REQ-882]
func TestIdnTheSameChainWithTheLimitOfTheTurnsRaisedIsOneObjectAndMakesTheSameObjectInAnyOrderOfTheRows(t *testing.T) {
	var want string
	for n, order := range []func([]string) []string{func(r []string) []string { return r }, idnReversed, func(r []string) []string { return idnRotated(r, 17) }} {
		s := rdfNew(t, pgiPlan(t, idnServerSource, idnChainMapping))
		_, counts := idnPipelineWith(s, t, idnChainServers(order(idnChain("c", 60, 30))...), rdfT0, 2+n, 7, 0, 0, 0)
		if counts.NewObjects != 1 || counts.Unsettled != 0 {
			t.Fatalf("%+v", counts)
		}
		got := idnState(s, t)
		for ref := range idnObjectsOf(s, t) {
			got += ref
		}
		if n == 0 {
			want = got
		} else if got != want {
			t.Errorf("order %d makes\n%s\nand the first order\n%s", n, got, want)
		}
	}
}

// [REQ-882] [REQ-2057]
func TestIdnAChainOfSerialNumbersThatUUIDsJoinIsAnObjectForEachSerialAndEachRefusedJoinIsToldAboutAsFastAsAChainThatJoins(t *testing.T) {
	// the chains of the test above with their serial numbers strong: every second join is of two serial numbers and is refused (ADR-0266 decision 2.4), which Go
	// decides, so this is how long a long refused chain takes beside a chain of the same length that joins whole
	for _, n := range []int{27, 110, 440} {
		took := map[string]time.Duration{}
		for name, c := range map[string]struct {
			mapping string
			texts   func(rows ...string) pgiTexts
			objects int
		}{"joined": {idnChainMapping, idnChainServers, 1}, "refused": {idnServerMapping, idnServers, (n + 1) / 2}} {
			s := rdfNew(t, pgiPlan(t, idnServerSource, c.mapping))
			began := kernel.SystemClock{}.Now()
			_, counts := idnPipelineWith(s, t, c.texts(idnChain("r", n, n/2)...), rdfT0, 2, 0, 0, 0, 0)
			took[name] = kernel.SystemClock{}.Now().Sub(began)
			objs, conflicts := len(idnObjectsOf(s, t)), idnfConflicts(s, t)
			// each uuid that two serial numbers claim is nobody's (ADR-0266 decision 2.4): the two records that give it lose it, and every record of the things that claim
			// it is told, which in this chain is every record. A record lost a key when one of its keys stands for no object
			lost := s.e.count(t, fmt.Sprintf(`SELECT count(DISTINCT k.rid) FROM "s_%d".calc_key k LEFT JOIN "s_%d".calc_newkey x USING (type_no, sig_hash) `+
				`JOIN "s_%d".calc_ref r ON r.rid = k.rid AND r.role = %d WHERE x.obj_no IS DISTINCT FROM r.target_no`, s.ref.KGNo, s.ref.KGNo, s.ref.KGNo, pgschema.RefRoleIdentity))
			told := s.e.count(t, fmt.Sprintf(`SELECT count(DISTINCT rid) FROM "s_%d".calc_problem WHERE kind = 'identity_conflict'`, s.ref.KGNo))
			wantLost, wantTold := 0, 0
			if name == "refused" {
				wantLost, wantTold = (n-1)/2*2, n
			}
			if lost != wantLost || told != wantTold || conflicts != told {
				t.Errorf("%s chain of %d records: %d records lost a key, %d are told in %d problems", name, n, lost, told, conflicts)
			}
			if objs != c.objects || counts.Unsettled != 0 || counts.Unresolved != 0 {
				t.Errorf("%s chain of %d records: %d objects (want %d), %+v", name, n, objs, c.objects, counts)
			}
		}
		t.Logf("a chain of %d records: joined in %v, refused in %v", n, took["joined"], took["refused"])
		if took["refused"] > 2*took["joined"]+2*time.Second {
			t.Errorf("a refused chain of %d records takes %v, a joined one %v", n, took["refused"], took["joined"])
		}
	}
}
