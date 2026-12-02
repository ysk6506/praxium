package pgingest

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

// The problems of the definitions made again in a run whose definitions changed (ADR-0146), on a real server. Every helper here starts with
// rck, so that none meets a name of another test file of this folder; they declare no method.

// rckSource has servers (their state is mapped by a refinement), a dataset that only attaches a role to them (mapped too), and racks.
const rckSource = `{"id":"src_rck","name":"rck","adapter":"file","datasets":[
 {"id":"ds_sv","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"status"}]},
 {"id":"ds_pw","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"mfr"},{"name":"serial"},{"name":"role"}]},
 {"id":"ds_rk","parser":"csv","natural_key":["rack_id"],"columns":[{"name":"rack_id"},{"name":"tag"}]}]}`

// rckMapping is the mapping of the source with the map of the states, the map of the roles and the column the identity of a rack is read from.
func rckMapping(status, role, rackKey string) string {
	return `{"refinements":[{"id":"r_sv","input":"ds_sv","ops":[{"op":"replace","column":"status","function":"map","map":{` + status + `}}]},
 {"id":"r_pw","input":"ds_pw","ops":[{"op":"replace","column":"role","function":"map","map":{` + role + `}}]}],
"feeds":[
 {"id":"f_sv","dataset":"r_sv","object_type":"PhysicalServer","creates_objects":true,"basis":"observed",
  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"power_state","column":"status"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_pw","dataset":"r_pw","object_type":"PhysicalServer","basis":"observed","attributes":[{"attribute":"role","column":"role"}],
  "identity":[{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":1}]},
 {"id":"f_rk","dataset":"ds_rk","object_type":"Rack","creates_objects":true,"basis":"declared",
  "attributes":[{"attribute":"name","column":"rack_id"},{"attribute":"asset_tag","column":"tag"}],
  "identity":[{"components":[{"property":"asset_tag","column":"` + rackKey + `"}],"priority":1}]}]}`
}

// The mappings of the runs: the first leaves the state "maint" and the role "db" out of its maps and reads the identity of a rack from its tag
// (one rack has none); the second has every value and reads the identity from the rack's id; the third maps "run" to a state the model does
// not have; the fourth reads the identity from the tag again and leaves the role "db" out.
var (
	rckM1 = rckMapping(`"run":"on"`, `"web":"compute"`, "tag")
	rckM2 = rckMapping(`"run":"on","maint":"unknown"`, `"web":"compute","db":"storage"`, "rack_id")
	rckM3 = rckMapping(`"run":"spinning","maint":"unknown"`, `"web":"compute","db":"storage"`, "rack_id")
	rckM4 = rckMapping(`"run":"spinning","maint":"unknown"`, `"web":"compute"`, "tag")
)

// rckTexts are the files of every run: a server whose state the first map has not, a role it has not, a rack with no tag, a key given twice
// and a line that cannot be read (a cell short). Without the racks when racks is false (the dataset is not given).
func rckTexts(racks bool) pgiTexts {
	t := pgiTexts{
		"ds_sv": "asset_id,mfr,serial,status\nSV1,Zorvane,sn1,run\nSV2,Zorvane,sn2,maint\nSV3,Zorvane,sn3,run\n",
		"ds_pw": "asset_id,mfr,serial,role\nP1,Zorvane,sn1,web\nP2,Zorvane,sn2,db\nP3,Zorvane,sn3,web\nP3,Zorvane,sn3,web\nP9,Zorvane\n",
	}
	if racks {
		t["ds_rk"] = "rack_id,tag\nR1,T1\nR2,\n"
	}
	return t
}

// rckNew is a KG with the source, and a server of it that runs the mapping given.
func rckNew(t *testing.T) *rdfSetup {
	t.Helper()
	return rdfNew(t, pgiPlan(t, rckSource, rckM1))
}

func rckServer(s *rdfSetup, t *testing.T, owner, mapping string) *flwServer {
	t.Helper()
	v := flwServerOf(s, t, owner, map[int64]*ingest.Plan{s.ref.SrcNo: pgiPlan(t, rckSource, mapping)})
	v.sizes.IdentifyRows, v.sizes.SettleRows = 2, 2
	return v
}

// rckRun runs the mapping on the files at the n-th time and gives the report's problems as "kind=n" in the order of the kinds.
func rckRun(s *rdfSetup, t *testing.T, mapping string, texts pgiTexts, n int) (ingest.FlowResult, string) {
	t.Helper()
	_, res := grdGo(rckServer(s, t, "server-a", mapping), t, texts, grdAt(n), nil)
	if res.End.Stage != ingest.RunSucceeded {
		t.Fatalf("the run %d came out as %+v", n, res.End)
	}
	return res, rckCounts(res.Report)
}

func rckCounts(r ingest.RunReport) string {
	var out []string
	for _, c := range r.Problems {
		out = append(out, fmt.Sprintf("%s=%d", c.Code, c.Count))
	}
	return strings.Join(out, " ")
}

// rckLines is the problems the records of the source have, as the command line reads them: "kind dataset key field", in that order.
func rckLines(s *rdfSetup, t *testing.T) string {
	t.Helper()
	list, total, err := s.e.st.SourceProblems(s.e.ctx, s.kg.ID, "src_rck", MaxSourceProblems)
	if err != nil || total != len(list) {
		t.Fatalf("%d of %d problems: %v", len(list), total, err)
	}
	var out []string
	for _, p := range list {
		out = append(out, strings.TrimSpace(p.Kind+" "+p.Dataset+" "+p.Key+" "+p.Field))
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

// rckFirst is what the first run leaves: the state and the role that the maps have not, the rack with no tag, and the key given twice.
const rckFirst = "duplicate_key ds_pw P3\ninvalid_value ds_pw P2 role\ninvalid_value ds_sv SV2 status\nmissing_identity ds_rk R2 tag"

// [REQ-984] [REQ-995]
func TestRckARunWhoseDefinitionsChangedMakesTheProblemsOfTheDefinitionsAgainForEveryRecordAndKeepsTheOnesOfTheSource(t *testing.T) {
	s := rckNew(t)
	if _, got := rckRun(s, t, rckM1, rckTexts(true), 0); got != "duplicate_key=1 invalid_value=2 missing_identity=1 unreadable_line=1" || rckLines(s, t) != rckFirst {
		t.Fatalf("the first run counted %s and left\n%s", got, rckLines(s, t))
	}
	// the maps mended and the racks read by their id, the racks not given: no record changed, the problems the definitions gave are gone, the
	// key given twice stays (a problem of the source) and the line that cannot be read is told again
	res, got := rckRun(s, t, rckM2, rckTexts(false), 1)
	if got != "unreadable_line=1" || rckLines(s, t) != "duplicate_key ds_pw P3" {
		t.Errorf("the run with the maps mended counted %s and left\n%s", got, rckLines(s, t))
	}
	if d := res.Report.Datasets; len(d) != 2 || d[0].Unchanged != 3 || d[1].Unchanged != 3 || res.Report.Diff.Rows == 0 {
		t.Errorf("the run with the maps mended compared %+v and changed %d rows", d, res.Report.Diff.Rows)
	}
	// a map that mends one record and breaks two others: only the two are left, counted once each
	if _, got := rckRun(s, t, rckM3, rckTexts(true), 2); got != "invalid_value=2 unreadable_line=1" ||
		rckLines(s, t) != "duplicate_key ds_pw P3\ninvalid_value ds_sv SV1 status\ninvalid_value ds_sv SV3 status" {
		t.Errorf("the run with a map that breaks two records counted %s and left\n%s", got, rckLines(s, t))
	}
	// the racks by their tag again while they are not given, and the role "db" left out: the rack with no tag and the role are problems again,
	// counted by this run (the receiving read no rack, and the role is the fourth step's), and the states the receiving read are counted once
	want := "duplicate_key ds_pw P3\ninvalid_value ds_pw P2 role\ninvalid_value ds_sv SV1 status\ninvalid_value ds_sv SV3 status\nmissing_identity ds_rk R2 tag"
	if _, got := rckRun(s, t, rckM4, rckTexts(false), 3); got != "invalid_value=3 missing_identity=1 unreadable_line=1" || rckLines(s, t) != want {
		t.Errorf("the run that brings two problems back counted %s and left\n%s", got, rckLines(s, t))
	}
	// the same definitions again: the run is as it was (a record that did not change keeps its lines, and the count is the rows read)
	if _, got := rckRun(s, t, rckM4, rckTexts(false), 4); got != "invalid_value=2 unreadable_line=1" || rckLines(s, t) != want {
		t.Errorf("the run with the same definitions counted %s and left\n%s", got, rckLines(s, t))
	}
	// a run that computes everything with the definitions the source applied (as after a restore) does not make them again
	s.e.exec(t, `UPDATE source_state SET full_compute = true WHERE src_no = $1`, s.ref.SrcNo)
	l, res := grdGo(rckServer(s, t, "server-a", rckM4), t, rckTexts(false), grdAt(5), nil)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,full") != "true" || grdCounts(s, t, l.No, "identify,recheck") != "" ||
		rckCounts(res.Report) != "invalid_value=2 unreadable_line=1" || rckLines(s, t) != want {
		t.Errorf("the run that computes everything came out as %s, counted %s and left\n%s", res.End.Stage, rckCounts(res.Report), rckLines(s, t))
	}
}

// [REQ-994] [REQ-984]
func TestRckARunTheSafeguardStopsLeavesTheProblemsAsTheyWereAndTheRunThatGoesOnMakesThemAgain(t *testing.T) {
	s := rckNew(t)
	rckRun(s, t, rckM1, rckTexts(true), 0)
	before := grdPermanent(s, t)
	v := rckServer(s, t, "server-a", rckM2)
	l, res := grdGo(v, t, rckTexts(true), grdAt(1), grdSafeguard(s, t, ingest.ServicePolicy))
	if res.End.Code != string(ingest.CodeGuardStop) || grdCounts(s, t, l.No, "identify,recheck") != "true" || grdPermanent(s, t) != before || rckLines(s, t) != rckFirst {
		t.Fatalf("the run stopped for its definitions came out as %+v, made the problems again %s, and left\n%s", res.End, grdCounts(s, t, l.No, "identify,recheck"), rckLines(s, t))
	}
	l, res = grdGo(v, t, rckTexts(true), grdAt(1), grdSafeguard(s, t, ingest.ServicePolicy, ingest.GuardDefinitionsChanged))
	if res.End.Stage != ingest.RunSucceeded || rckCounts(res.Report) != "unreadable_line=1" || rckLines(s, t) != "duplicate_key ds_pw P3" {
		t.Errorf("the run accepted came out as %s, counted %s and left\n%s", res.End.Stage, rckCounts(res.Report), rckLines(s, t))
	}
}

// rckMany keeps n racks with no tag as raw records of the source (made in the database, as a run before would leave them) under definitions
// the source applied that are not the run's, runs it with no rack shown and gives what the units that write the problems made again read.
func rckMany(t *testing.T, n, size int) *grdReads {
	t.Helper()
	s := grdAlone(t, pgiPlan(t, rckSource, rckM1))
	s.e.exec(t, fmt.Sprintf(`INSERT INTO %s (src_no, dataset_no, key, raw_hash, fields, decl_rev, opened_seq, fate)
		SELECT $1, $2, 'R' || g, '\x00', ARRAY['R' || g, ''], 0, 1, 0 FROM generate_series(1, %d) g`, pgiTable(s.ref, pgschema.TableRawRecord), n), s.ref.SrcNo, s.rdfNo("ds_rk"))
	s.e.exec(t, fmt.Sprintf(`ANALYZE %s`, pgiTable(s.ref, pgschema.TableRawRecord)))
	s.e.exec(t, `UPDATE source_state SET applied_definition_set = '\x00'::bytea WHERE src_no = $1`, s.ref.SrcNo)
	v := rckServer(s, t, "server-a", rckM1)
	v.sizes.IdentifyRows = size
	v.clock.Set(grdAt(0))
	reads := grdReadsOf("write the problems made again")
	reads.indexed = true
	s.e.st.identSeen = reads.grdExplain
	l := flwOpen(v, t)
	texts := pgiTexts{"ds_sv": "asset_id,mfr,serial,status\n", "ds_pw": "asset_id,mfr,serial,role\n", "ds_rk": "rack_id,tag\n"}
	res, err := grdBig(v, texts).Run(s.e.ctx, l, nil)
	s.e.st.identSeen = nil
	if err != nil || res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,recheck") != "true" {
		t.Fatalf("the run of %d racks came out as %+v: %v", n, res, err)
	}
	// every rack is a problem again, and the run counts them: it read none of their rows
	if got := rckCounts(res.Report); got != fmt.Sprintf("missing_identity=%d", n) {
		t.Fatalf("the run of %d racks counted %s", n, got)
	}
	return reads
}

// [REQ-995]
func TestRckAUnitThatWritesTheProblemsMadeAgainReadsWhatGoesWithItsRecordsSoTheRunGoesWithTheRecordsAndNotWithTheirSquare(t *testing.T) {
	const m, size = 100, 25
	small, large := rckMany(t, m, size), rckMany(t, 3*m, size)
	for _, c := range []struct {
		reads *grdReads
		n     int
	}{{small, m}, {large, 3 * m}} {
		if got := c.reads.units["write the problems made again"]; got != c.n/size {
			t.Errorf("%d records: %d units wrote problems", c.n, got)
		}
		// one probe of the records of the run and one of the rows received for a problem of a record of the unit
		if rec, stage := c.reads.grdOf("write the problems made again", "calc_record"), c.reads.grdOf("write the problems made again", "stage_record"); rec == 0 || rec > size || stage > size {
			t.Errorf("%d records: a unit read %v records of the run and %v rows received, more than its %d", c.n, rec, stage, size)
		}
	}
}

// [REQ-996] [REQ-995]
func TestRckARunWhoseDefinitionsChangedDiscardedInItsCleaningLeavesTheNextRunToMakeTheProblemsAgain(t *testing.T) {
	s := rckNew(t)
	rckRun(s, t, rckM1, rckTexts(true), 0)
	// the cleaning took the problems of its first bucket away and was cut in the second: half of the records have their lines of before
	l := grdLeave(rckServer(s, t, "server-a", rckM2), t, rckTexts(true), grdAt(1), grdStlSeen, "take away the problems of what the run computed", 2)
	w := rckServer(s, t, "server-b", rckM2)
	if end, err := flwFlowOf(w, rckTexts(true)).Discard(s.e.ctx, flwTakeOver(w, t, l.No)); err != nil || end.Stage != ingest.RunDiscarded || !end.Full {
		t.Fatalf("the discard came out as %+v: %v", end, err)
	}
	// the source did not apply the definitions (the cleaning did not get to it), so the next run makes the problems again
	l, res := grdGo(w, t, rckTexts(true), grdAt(2), nil)
	if res.End.Stage != ingest.RunSucceeded || grdCounts(s, t, l.No, "identify,recheck") != "true" || rckLines(s, t) != "duplicate_key ds_pw P3" {
		t.Errorf("the run after the discard came out as %s, made the problems again %s, and left\n%s", res.End.Stage, grdCounts(s, t, l.No, "identify,recheck"), rckLines(s, t))
	}
}

// rckGoOn takes the run over by the server and runs it until the hook cuts it at the n-th statement of the name given.
func rckGoOn(v *flwServer, t *testing.T, texts pgiTexts, no int64, set func(*Store, identObserver), what string, n int) {
	t.Helper()
	ctx, cancel := context.WithCancel(v.s.e.ctx)
	defer cancel()
	set(v.s.e.st, grdCutAt(what, n, cancel))
	defer set(v.s.e.st, nil)
	v.clock.Set(grdAt(1).Add(time.Hour))
	if res, err := flwFlowOf(v, texts).Run(ctx, flwTakeOver(v, t, no), nil); err != nil || res.Left != ingest.LeftShutdown {
		t.Fatalf("the run cut at %s came out as %+v: %v", what, res, err)
	}
}

// [REQ-986] [REQ-995]
func TestRckARunWhoseDefinitionsChangedCutInItsKeysAndInItsCleaningEndsAsTheRunThatWasNot(t *testing.T) {
	ref := rckNew(t)
	rckRun(ref, t, rckM1, rckTexts(true), 0)
	want, wantCounts := rckRun(ref, t, rckM3, rckTexts(true), 1)
	s := rckNew(t)
	rckRun(s, t, rckM1, rckTexts(true), 0)
	// cut where the second unit writes the problems made again (the first is done), then where the cleaning takes the problems away the
	// second time (the first bucket is done), each time by a server that goes down
	l := grdLeave(rckServer(s, t, "server-a", rckM3), t, rckTexts(true), grdAt(1), grdIdentSeen, "write the problems made again", 2)
	if got := grdCounts(s, t, l.No, "identify,phase"); got != phaseRebuild {
		t.Fatalf("the run was cut at %s", got)
	}
	rckGoOn(rckServer(s, t, "server-b", rckM3), t, rckTexts(true), l.No, grdStlSeen, "take away the problems of what the run computed", 2)
	if flwStage(s, t, l.No) != ingest.RunSettling || grdCounts(s, t, l.No, "settle,cur") == "0" {
		t.Fatalf("the run was cut %s at %s", flwStage(s, t, l.No), grdCounts(s, t, l.No, "settle,cur"))
	}
	u := rckServer(s, t, "server-c", rckM3)
	u.clock.Set(grdAt(1).Add(2 * time.Hour))
	res, err := flwFlowOf(u, rckTexts(true)).Run(s.e.ctx, flwTakeOver(u, t, l.No), nil)
	if err != nil || res.End.Stage != ingest.RunSucceeded || rckCounts(res.Report) != wantCounts || grdReport(t, res.Report) != grdReport(t, want.Report) {
		t.Fatalf("the run taken over came out as %+v (%v), counting %s and the run that was not cut %s", res.End, err, rckCounts(res.Report), wantCounts)
	}
	if rckLines(s, t) != rckLines(ref, t) || grdContent(s, t) != grdContent(ref, t) {
		t.Errorf("the run taken over left\n%s\nand the run that was not cut\n%s", rckLines(s, t), rckLines(ref, t))
	}
}
