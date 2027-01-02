package pgingest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The range of an identification (ADR-0266 decision 9, identify_scope.go): the records of the objects that a change may move, and of what stands under them, are records of
// the run before any object is given; a set of keys that is still given widens nothing; and what a run reads for it does not grow with the KG.

const idnScopeSource = `{"id":"src_idn","name":"idn","adapter":"file","datasets":[
 {"id":"ds_s","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial"},{"name":"manufacturer"},{"name":"uuid"}]},
 {"id":"ds_c","parser":"csv","natural_key":["cpu_id"],"columns":[{"name":"cpu_id"},{"name":"manufacturer"},{"name":"serial"},{"name":"socket"}]}]}`

// idnScopeMapping is the servers with their processors, each identified in its server by the serial number.
const idnScopeMapping = `{"feeds":[
 {"id":"f_s","dataset":"ds_s","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"}],
  "identity":[{"components":[{"property":"manufacturer","column":"manufacturer"},{"property":"serial_number","column":"serial"}],"priority":1},
              {"components":[{"property":"system_uuid","column":"uuid"}],"priority":2}]},
 {"id":"f_c","dataset":"ds_c","object_type":"Cpu","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"cpu_id"}],
  "identity":[{"components":[{"context":"PART_OF","parent":{"object_type":"PhysicalServer","identity":{"components":[{"property":"manufacturer","column":"manufacturer"},
   {"property":"serial_number","column":"serial"}]}}},{"property":"socket_id","column":"socket"}],"priority":1}]}]}`

// idnScopeWorld is the rows of the two datasets: the given servers and processors, and others that share nothing with them.
type idnScopeWorld struct {
	servers, cpus []string
	others        int
}

func (w idnScopeWorld) texts() pgiTexts {
	servers, cpus := slices.Clone(w.servers), slices.Clone(w.cpus)
	for i := range w.others {
		n := strconv.Itoa(i)
		servers = append(servers, "Z"+n+",snz"+n+",Zorvane,uz"+n)
		cpus = append(cpus, "cZ"+n+",Zorvane,snz"+n+",0")
	}
	return pgiTexts{"ds_s": "asset_id,serial,manufacturer,uuid\n" + idnJoin(servers...), "ds_c": "cpu_id,manufacturer,serial,socket\n" + idnJoin(cpus...)}
}

// idnScopeRun identifies the rows of the world with the decisions given, at the hour n.
func idnScopeRun(s *rdfSetup, t *testing.T, w idnScopeWorld, n int, exc []ingest.IdentityException) (ingest.RunLease, ingest.IdentifyCounts) {
	t.Helper()
	l := s.e.open(t, s.kg, s.plan.Source.ID, "server-a")
	if _, err := s.e.st.Receive(s.e.ctx, l, ingest.Intake{Reader: w.texts(), Plan: s.plan, Options: ingest.PageOptions{MaxRows: 500}}); err != nil {
		t.Fatal(err)
	}
	if _, err := ingest.RunRawDiff(s.e.ctx, s.e.st, l, s.rdfStart(rdfT0.Add(time.Duration(n)*time.Hour), 0)); err != nil {
		t.Fatal(err)
	}
	start := idnStart(s, 0, 1)
	start.Exceptions = exc
	counts, err := ingest.RunIdentify(s.e.ctx, s.e.st, l, start, ingest.NewPlanKeys(map[int64]*ingest.Plan{s.ref.SrcNo: s.plan}))
	if err != nil {
		t.Fatal(err)
	}
	return l, counts
}

// idnScopeFirst is a KG with the world in it.
func idnScopeFirst(t *testing.T, w idnScopeWorld) *rdfSetup {
	t.Helper()
	s := rdfNew(t, pgiPlan(t, idnScopeSource, idnScopeMapping))
	idnScopeKeep(s, t, w, 0)
	return s
}

// idnScopeKeep identifies the world and keeps what came of it, so that the next run finds it.
func idnScopeKeep(s *rdfSetup, t *testing.T, w idnScopeWorld, n int) {
	t.Helper()
	l, _ := idnScopeRun(s, t, w, n, nil)
	idnApply(s, t)
	s.rdfSettle(t, l)
}

// idnScopeRange is the records of the run, by their natural keys.
func idnScopeRange(s *rdfSetup, t *testing.T) string {
	t.Helper()
	var keys string
	if err := s.e.admin.QueryRowContext(s.e.ctx, fmt.Sprintf(`SELECT COALESCE(string_agg(key, ' ' ORDER BY key COLLATE "C"), '') FROM "s_%d".calc_record`, s.ref.KGNo)).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	return keys
}

// [REQ-882] [REQ-883]
func TestIdnTheRecordsOfTheObjectsAChangeMayMoveAndOfWhatStandsUnderThemAreInTheRange(t *testing.T) {
	// A and A2 are one server, B is another; each has a processor
	first := idnScopeWorld{servers: []string{"A,sn1,Zorvane,u1", "A2,sn1,Zorvane,u1b", "B,sn2,Zorvane,u2"},
		cpus: []string{"cA,Zorvane,sn1,0", "cB,Zorvane,sn2,0"}, others: 20}
	s := idnScopeFirst(t, first)

	// B reads the serial of A: the two may be one, so the records of both and their processors are records of the run
	second := first
	second.servers = []string{"A,sn1,Zorvane,u1", "A2,sn1,Zorvane,u1b", "B,sn1,Zorvane,u2"}
	_, counts := idnScopeRun(s, t, second, 1, nil)
	if got := idnScopeRange(s, t); got != "A A2 B cA cB" {
		t.Errorf("the range is %q (%+v)", got, counts)
	}
}

// [REQ-882] [REQ-883]
func TestIdnASetOfKeysThatIsStillGivenWidensTheRangeToNothingUnderTheObjects(t *testing.T) {
	first := idnScopeWorld{servers: []string{"A,sn1,Zorvane,u1"}, cpus: []string{"cA,Zorvane,sn1,0"}, others: 5}
	// A2 gives the keys A gives, a set A still gives (it joins nothing A does not), and A3 gives one of them: A and the processor are not looked at (ADR-0266 decision 9)
	for name, c := range map[string]struct{ row, want string }{"the same keys": {"A2,sn1,Zorvane,u1", "A2"}, "one of the keys": {"A3,sn1,Zorvane,", "A3"}} {
		t.Run(name, func(t *testing.T) {
			s := idnScopeFirst(t, first)
			second := first
			second.servers = append(slices.Clone(first.servers), c.row)
			idnScopeRun(s, t, second, 1, nil)
			if got := idnScopeRange(s, t); got != c.want {
				t.Errorf("the range is %q, want %q", got, c.want)
			}
		})
	}
}

// [REQ-882] [REQ-883]
func TestIdnARecordThatMovesBetweenSetsOfKeysThatOthersGiveLeavesTheObjectsOutOfTheRange(t *testing.T) {
	first := idnScopeWorld{servers: []string{"A,sn1,Zorvane,u1", "A2,sn1,Zorvane,u1", "B,sn2,Zorvane,u2"}, cpus: []string{"cA,Zorvane,sn1,0", "cB,Zorvane,sn2,0"}, others: 5}
	s := idnScopeFirst(t, first)
	// A2 now gives what B gives: both sets of keys are given as before, so no object moves; the records that share a key with A2 are read, what stands under them is not
	second := first
	second.servers = []string{"A,sn1,Zorvane,u1", "A2,sn2,Zorvane,u2", "B,sn2,Zorvane,u2"}
	idnScopeRun(s, t, second, 1, nil)
	if got := idnScopeRange(s, t); got != "A A2 B" {
		t.Errorf("the range is %q", got)
	}
}

// [REQ-1706] [REQ-883]
func TestIdnTheOtherSideOfADecisionIsInTheRange(t *testing.T) {
	first := idnScopeWorld{servers: []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2"}}
	exc := []ingest.IdentityException{{TypeNo: idnServerTypeNo(t), A: idnKey(t, idnUUIDKey, "u1"), B: idnKey(t, idnUUIDKey, "u2")}}
	s := idnScopeFirst(t, first)
	second := first
	second.servers = []string{"A,sn1,Zorvane,u9", "B,sn2,Zorvane,u2"}
	idnScopeRun(s, t, second, 1, exc)
	if got := idnScopeRange(s, t); got != "A B" {
		t.Errorf("the range is %q", got)
	}
}

// [REQ-882] [REQ-883]
func TestIdnTheObjectWhoseIdAKeyMakesIsInTheRange(t *testing.T) {
	first := idnScopeWorld{servers: []string{"A,sn1,Zorvane,u1"}, others: 5}
	s := idnScopeFirst(t, first)
	// A reads another serial and stays the object its first serial made; then the line of that serial is gone
	second := first
	second.servers = []string{"A,sn7,Zorvane,u1"}
	idnScopeKeep(s, t, second, 1)
	s.e.exec(t, fmt.Sprintf(`DELETE FROM "s_%d".object_key k USING "s_%d".object o WHERE o.obj_no = k.obj_no AND o.ref = '%s'`, s.ref.KGNo, s.ref.KGNo, idnScopeRefOfSerial(t, s, "sn7")))
	// N gives the first serial: only the id it makes says whose it is
	third := second
	third.servers = []string{"A,sn7,Zorvane,u1", "N,sn1,Zorvane,"}
	idnScopeRun(s, t, third, 2, nil)
	if got := idnScopeRange(s, t); got != "A N" {
		t.Errorf("the range is %q", got)
	}
}

// idnScopeRefOfSerial is the id of the object the line of a serial number points to.
func idnScopeRefOfSerial(t *testing.T, s *rdfSetup, serial string) string {
	t.Helper()
	var ref string
	sig := idnKey(t, idnSerialKey, "Zorvane", strings.ToUpper(serial))
	if err := s.e.admin.QueryRowContext(s.e.ctx, fmt.Sprintf(`SELECT o.ref FROM "s_%d".object_key k JOIN "s_%d".object o ON o.obj_no = k.obj_no WHERE k.sig_hash = $1`,
		s.ref.KGNo, s.ref.KGNo), sig[:]).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	return ref
}

// [REQ-883] [REQ-982]
func TestIdnWhatTheRangeOfAChangeReadsDoesNotGrowWithTheKG(t *testing.T) {
	first := idnScopeWorld{servers: []string{"A,sn1,Zorvane,u1", "B,sn2,Zorvane,u2"}, cpus: []string{"cA,Zorvane,sn1,0", "cB,Zorvane,sn2,0"}, others: 1_500}
	s := idnScopeFirst(t, first)
	s.e.exec(t, `ANALYZE`)
	second := first
	second.servers = []string{"A,sn1,Zorvane,u1", "B,sn1,Zorvane,u2"}
	plans := &idnPlans{most: map[string]*idnRead{}}
	s.e.st.identSeen = plans.idnHook
	defer func() { s.e.st.identSeen = nil }()
	idnScopeRun(s, t, second, 1, nil)
	if got := idnScopeRange(s, t); got != "A B cA cB" {
		t.Errorf("the range is %q", got)
	}
	for _, what := range []string{"mark what the changed keys reach", "add the records the range reaches"} {
		read := plans.most[what]
		if read == nil {
			t.Fatalf("the statement %q was not run", what)
		}
		t.Logf("%q read %v", what, read.rows)
		for _, table := range []string{"record_key", "record_ref", "object_key", "object", "link", "raw_record"} {
			for name, n := range read.rows {
				if (name == table || strings.HasPrefix(name, table+"_p")) && n > 60 {
					t.Errorf("%q reads %.0f rows of %s in a KG of %d servers", what, n, name, first.others)
				}
			}
		}
	}
}
