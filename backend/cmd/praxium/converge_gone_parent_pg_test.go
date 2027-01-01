package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The processors and the deployments of the made-up world stand on a server by its key. When the records of that server are gone and theirs are not, a KG built from
// nothing has none of them, so the kept KG closes them, with their identifiers and links, and finds them again when the server comes back (ADR-0265).

// cvgWorld is the made-up world with its three sources read once.
func cvgWorld(t *testing.T) *cvgCase {
	t.Helper()
	s := cvgUp(t)
	c := &cvgCase{s: s, rd: cvgOpen(t, s.dsn), rng: kernel.NewSeededRng(1), data: cvgStart(), absorbed: map[string][]string{}, opened: map[string]cvgOpened{}}
	s.cvgPublish(c.data)
	for _, source := range []string{"src_a", "src_b", "src_c"} {
		c.read(t, source)
	}
	t.Cleanup(func() { t.Logf("the steps: %s", strings.Join(c.history, "; ")) })
	return c
}

// [REQ-2031]
func TestCvgWhatStandsOnAServerWhoseRecordsAreGoneIsClosedAndComesBackWithIt(t *testing.T) {
	c := cvgWorld(t)
	// a-1 is the server c-1, c-2 and d-1 stand on, b-1 the one u-1 does
	c.takeOrPut(t, "src_a", "a-1")
	if !c.same(t, 1, 1, "a-1 is gone") {
		return
	}
	c.takeOrPut(t, "src_b", "b-1")
	if !c.same(t, 1, 2, "b-1 is gone") {
		return
	}
	// a record of a part that changes while its server is gone makes no part
	c.data.vendor["c-1"], c.data.vendor["u-1"] = "Initech", "Initech"
	c.s.cvgPublish(c.data)
	c.read(t, "src_c")
	if !c.same(t, 1, 3, "the parts change while their servers are gone") {
		return
	}
	c.takeOrPut(t, "src_a", "a-1")
	if !c.same(t, 1, 4, "a-1 is back") {
		return
	}
	c.takeOrPut(t, "src_b", "b-1")
	c.same(t, 1, 5, "b-1 is back")
}

// cvgMerge decides that the servers of two names are one, the first one staying, and waits until it is applied.
func (c *cvgCase) cvgMerge(t *testing.T, survivor, absorbed string) string {
	t.Helper()
	ids := c.s.splServers(t)
	c.s.splDecide(t, c.s.splCandidate(t, ids[survivor], ids[absorbed]), "same", ids[survivor])
	c.s.splApplied(t, "merge", 1)
	c.note("%s is merged into %s", absorbed, survivor)
	return ids[absorbed]
}

// [REQ-2032]
func TestCvgAnAbsorbedRecordThatComesBackAfterTheSplitHasItsLinksAgain(t *testing.T) {
	c := cvgWorld(t)
	absorbed := c.cvgMerge(t, "a-1", "b-1")
	if !c.same(t, 1, 1, "merged") {
		return
	}
	c.takeOrPut(t, "src_b", "b-1")
	if !c.same(t, 1, 2, "b-1 is gone") {
		return
	}
	c.s.splRevert(t, absorbed)
	// no record of the absorbed object is there, so nothing is split off until it is read again (ADR-0266 decision 1)
	splWait(t, "the split is computed", nil, func() bool { return c.s.splComputed(t) })
	c.note("b-1 is split off")
	if !c.same(t, 1, 3, "split") {
		return
	}
	c.takeOrPut(t, "src_b", "b-1")
	c.same(t, 1, 4, "b-1 is back")
}

// [REQ-2033]
func TestCvgALinkSaysTheRecordThatMakesItAfterAKeyMovedToAnotherRecord(t *testing.T) {
	c := cvgWorld(t)
	// b-1 and b-3 stand in the same rack: the server of the key uuid-1 is said by b-3 from now on, with a link of the same content
	c.data.b[0].key, c.data.b[2].key = "uuid-1x", "uuid-1"
	c.note("src_b: b-3 has the key of b-1")
	c.s.cvgPublish(c.data)
	c.read(t, "src_b")
	c.same(t, 1, 1, "the key moved")
}

// [REQ-2034]
// A release before this one closed a server whose record was gone and kept what stood on it, with the identifiers of the server open. The upgrade closes the identifiers and
// marks the records of what stood on it, so that the next run of their source closes them.
func TestCvgTheUpgradeClosesWhatAnEarlierReleaseKeptOnAClosedServer(t *testing.T) {
	c := cvgWorld(t)
	ids := c.s.splServers(t)
	// the state that release left: the record and the server are closed, with its links, and nothing else is touched
	c.data.gone["a-1"] = true
	c.note("src_a: a-1 is gone, as an earlier release took it")
	c.s.cvgPublish(c.data)
	schema := c.s.mprSchema(t)
	var no, seq int64
	if err := c.s.db.QueryRow(`SELECT obj_no FROM `+schema+`.object WHERE ref = $1`, ids["a-1"]).Scan(&no); err != nil {
		t.Fatal(err)
	}
	if err := c.s.db.QueryRow(`SELECT max(change_seq) FROM ` + schema + `.change_batch`).Scan(&seq); err != nil {
		t.Fatal(err)
	}
	old := fmt.Sprintf(`UPDATE %[1]s.object SET retired_seq = %[3]d WHERE obj_no = %[2]d;
		INSERT INTO %[1]s.link_hist SELECT l.*, %[3]d FROM %[1]s.link l WHERE l.src = %[2]d OR l.dst = %[2]d;
		DELETE FROM %[1]s.link WHERE src = %[2]d OR dst = %[2]d;
		DELETE FROM %[1]s.raw_record w USING %[1]s.record_ref x WHERE x.target_no = %[2]d AND x.role = 1 AND w.src_no = x.src_no AND w.dataset_no = x.dataset_no AND w.key = x.key;
		DELETE FROM %[1]s.record_ref x WHERE (x.src_no, x.dataset_no, x.key) IN (SELECT y.src_no, y.dataset_no, y.key FROM %[1]s.record_ref y WHERE y.target_no = %[2]d AND y.role = 1)`,
		schema, no, seq)
	if _, err := c.s.db.Exec(old); err != nil {
		t.Fatal(err)
	}
	// the part of the upgrade that mends it, as the migration runs it, with the ledger of the merges it read, which a later step drops (0041)
	if _, err := c.s.db.Exec(`CREATE TABLE dup_merge (kg_id text, absorbed text, state text)`); err != nil {
		t.Fatal(err)
	}
	script, err := os.ReadFile("../../internal/pgconn/migrations/0039_dup_merge_recompute.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, blocks, found := strings.Cut(string(script), "\nDO $$")
	if !found {
		t.Fatal("the upgrade has no block to mend with")
	}
	if _, err := c.s.db.Exec("DO $$" + blocks); err != nil {
		t.Fatal(err)
	}
	c.read(t, "src_c")
	c.same(t, 1, 1, "upgraded and the parts read")
}

// [REQ-2036]
func TestCvgTheChildrenOfAKeyNoRecordGivesAnyMoreAreClosedAndComeBackWithIt(t *testing.T) {
	c := cvgWorld(t)
	// the processor u-1 stands on the server of the key uuid-1: its record stays, but its key is another one
	c.data.b[0].key = "uuid-1x"
	c.note("src_b: the key of b-1 is uuid-1x")
	c.s.cvgPublish(c.data)
	c.read(t, "src_b")
	if !c.same(t, 1, 1, "the key of the parent changed") {
		return
	}
	c.data.b[0].key = "uuid-1"
	c.note("src_b: the key of b-1 is uuid-1 again")
	c.s.cvgPublish(c.data)
	c.read(t, "src_b")
	c.same(t, 1, 2, "the key of the parent is back")
}

// [REQ-2037]
func TestCvgAMergedServerKeepsOnlyTheChildrenOfTheKeysItsRecordsGiveNow(t *testing.T) {
	c := cvgWorld(t)
	absorbed := c.cvgMerge(t, "a-1", "b-1")
	step := 0
	moved := func(what, source string, key *string, to string) bool {
		step++
		*key = to
		c.note("%s: %s", source, what)
		c.s.cvgPublish(c.data)
		c.read(t, source)
		return c.same(t, 1, step, what)
	}
	// the key of the absorbed record changes, then the one of the record that stays
	if !moved("the key of b-1 is uuid-1x", "src_b", &c.data.b[0].key, "uuid-1x") || !moved("the key of b-1 is uuid-1 again", "src_b", &c.data.b[0].key, "uuid-1") ||
		!moved("the serial number of a-1 is SN-1x", "src_a", &c.data.a[0].key, "SN-1x") || !moved("the serial number of a-1 is SN-1 again", "src_a", &c.data.a[0].key, "SN-1") {
		return
	}
	// the record that stays is gone while the absorbed one feeds the server: what stands on the key of the one that is gone has no parent
	c.takeOrPut(t, "src_a", "a-1")
	if !c.same(t, 1, 5, "a-1 is gone while b-1 is merged into it") {
		return
	}
	c.takeOrPut(t, "src_a", "a-1")
	if !c.same(t, 1, 6, "a-1 is back") {
		return
	}
	c.s.splRevert(t, absorbed)
	c.s.splApplied(t, "split", 1)
	c.note("b-1 is split off")
	c.same(t, 1, 7, "split")
}

// [REQ-2039]
func TestCvgAChildOfTwoParentsKeepsTheLineAMergeAddedWhenAKeyOfOneParentChanges(t *testing.T) {
	c := cvgWorld(t)
	// the deployment d-1 has two parents, an image and the server of SN-1, which is merged into the server of b-3
	c.cvgMerge(t, "b-3", "a-1")
	c.data.b[2].key = "uuid-3x"
	c.note("src_b: the key of b-3 is uuid-3x")
	c.s.cvgPublish(c.data)
	c.read(t, "src_b")
	c.same(t, 1, 1, "a key of the server that stays changed")
}

// [REQ-2031]
// The server that stayed in a merge has no record of its own any more when the other one is split off: it is closed, and what stood on it by its key is closed with it at
// once, before any source is read again.
func TestCvgASplitAfterTheSurvivorsRecordIsGoneClosesWhatStoodOnIt(t *testing.T) {
	c := cvgWorld(t)
	absorbed := c.cvgMerge(t, "a-1", "b-1")
	c.takeOrPut(t, "src_a", "a-1")
	if !c.same(t, 1, 1, "a-1 is gone while merged") {
		return
	}
	c.s.splRevert(t, absorbed)
	c.s.splApplied(t, "split", 1)
	c.note("b-1 is split off")
	if !c.same(t, 1, 2, "split") {
		return
	}
	c.takeOrPut(t, "src_a", "a-1")
	c.same(t, 1, 3, "a-1 is back")
}
