package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The upgrade from v0.1.0-beta.3 (ADR-0266 decision 6): migrations to 0028, generator 16, no merges and no copy of the keys. Where beta.3 got a record that gave a key
// of each of two objects, it told a conflict and kept them apart.
//
// The database of beta.3 is made up here and not by the program of that release, so that no dump of it is kept in the repository. This build reads the made up records
// of upbSteps with a mapping of src_b that has no serial number among its keys, which leaves the same objects, links and raw records as beta.3 left; the database is
// then taken back to what beta.3 had (upbAge) and the definitions get the mapping with the key, which beta.3 had all along. Every helper starts with upb.

const (
	upbSourceB = `{"version":1,"id":"src_b","adapter":"http","connection":{"base_url":%q,"auth":{"kind":"bearer","credential":{"secret_id":"sec_b"}}},
	  "datasets":[{"id":"ds_servers","request":{"path":"/servers"},"response_format":"json_lines","natural_key":["asset_id"],
	  "columns":[{"name":"asset_id"},{"name":"uuid"},{"name":"ip"},{"name":"host"},{"name":"mfr"},{"name":"serial"}]}]}`
	upbFeedB = `{"id":"f_src_b","dataset":"ds_servers","object_type":"PhysicalServer","creates_objects":true,"basis":"declared",
	  "attributes":[{"attribute":"name","column":"asset_id"},{"attribute":"system_uuid","column":"uuid"},{"attribute":"primary_address","column":"ip"},{"attribute":"hostname","column":"host"}],
	  "identity":[{"components":[{"property":"system_uuid","column":"uuid"}],"priority":1}%s]}`
	// upbSerialKey is the key of src_a in src_b, after its own.
	upbSerialKey = `,{"components":[{"property":"manufacturer","column":"mfr"},{"property":"serial_number","column":"serial"}],"priority":2}`
)

// upbShape is the third source: the processors, named by the serial number of their server or by its system uuid.
var upbShape = mprShape{u: true}

func upbServerB(asset, uuid, ip, serial string) string {
	mfr := ""
	if serial != "" {
		mfr = "Acme"
	}
	return fmt.Sprintf(`{"asset_id":%q,"uuid":%q,"ip":%q,"host":"h-%s.example.test","mfr":%q,"serial":%q}`, asset, uuid, ip, asset, mfr, serial)
}

// upbSteps are what the sources said, one read of each after another. At first every record is a thing of its own. Then b-1 and b-5 give the serial numbers of a-1 and
// a-4, which are the same things, and b-4 gives the uuid of b-2 with the serial number of a-2, which is not: b-2 has another serial number.
var upbSteps = []func(s *splServer){
	func(s *splServer) {
		s.a.set("/servers", splServerA("a-1", "SN-1", "192.0.2.10"), splServerA("a-2", "SN-2", "192.0.2.20"), splServerA("a-4", "SN-4", "192.0.2.40"))
		s.b.set("/servers", upbServerB("b-1", "uuid-1", "192.0.2.10", ""), upbServerB("b-2", "uuid-2", "192.0.2.21", "SN-3"), upbServerB("b-5", "uuid-5", "192.0.2.40", ""))
		s.c.set("/images", `{"image_id":"im-1","digest":"sha256:0001"}`)
		s.c.set("/cpus", `{"cpu_id":"c-1","mfr":"Acme","serial":"SN-1","socket":"0","vendor":"Acme"}`)
		s.c.set("/cpus_u", `{"cpu_id":"u-1","uuid":"uuid-1","socket":"0"}`)
	},
	func(s *splServer) {
		s.b.set("/servers", upbServerB("b-1", "uuid-1", "192.0.2.10", "SN-1"), upbServerB("b-2", "uuid-2", "192.0.2.21", "SN-3"), upbServerB("b-5", "uuid-5", "192.0.2.40", "SN-4"),
			upbServerB("b-4", "uuid-2", "192.0.2.22", "SN-2"))
	},
}

// upbRig is a server whose definitions have the mapping of src_b without the key of src_a, and whose sources say what they said at first.
func upbRig(t *testing.T) *splServer {
	t.Helper()
	return upbRigWith(t, "")
}

// upbRigWith is upbRig with more keys in the mapping of src_b that stands for beta.3; the mapping after upbBeta3 does not have them.
func upbRigWith(t *testing.T, keys string) *splServer {
	t.Helper()
	s := splStartWith(t, func(b *splAPI) (string, string) {
		return fmt.Sprintf(upbSourceB, "http://"+b.hostPort()+"/v1"), impMapping("src_b", fmt.Sprintf(upbFeedB, keys))
	}, func(c *splAPI) (string, string) { return mprSource(c.hostPort(), upbShape), mprMapping(1, upbShape) })
	upbSteps[0](s)
	return s
}

// upbBeta3 has the server read every step, does what then gives (nil: nothing), stops the server and takes its database back to what beta.3 left. The definitions then
// have the key of src_a in src_b.
func upbBeta3(t *testing.T, s *splServer, then func()) {
	t.Helper()
	upbBeta3With(t, s, "", then)
}

// upbBeta3With is upbBeta3 for a mapping of src_b that has more keys after it too.
func upbBeta3With(t *testing.T, s *splServer, keys string, then func()) {
	t.Helper()
	for _, step := range upbSteps {
		step(s)
		for _, source := range []string{"src_a", "src_b", "src_c"} {
			s.splRun(t, source)
		}
	}
	if then != nil {
		then()
	}
	s.stop()
	upbAge(t, s.dsn)
	source, mapping := fmt.Sprintf(upbSourceB, "http://"+s.b.hostPort()+"/v1"), impMapping("src_b", fmt.Sprintf(upbFeedB, upbSerialKey+keys))
	if code, out, errOut := impImport(t, s.r.e.w, s.r.e.dataDir, source, mapping); code != exitOK {
		t.Fatalf("import: %d %s%s", code, out, errOut)
	}
}

// upbAge leaves in the database what beta.3 had: its migrations and generator, no copy of the keys, and an identity history that says no cause of a merge.
func upbAge(t *testing.T, dsn string) {
	t.Helper()
	upgAgeTo(t, dsn, pgconn.NewTestDatabaseMigratedThrough(t, 28), upgNumbers{migration: 28, generator: 16, rules: 5})
	db := cvgSQL(t, dsn)
	for _, stmt := range []string{`DROP TABLE s_1.record_key`, `ALTER TABLE s_1.identity_event DROP COLUMN cause, DROP COLUMN absorbed_keys, DROP COLUMN rep_hash, DROP COLUMN rep_feed`} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
}

// upbNames are the ids of the live objects of the database before the upgrade, by their names.
func upbNames(t *testing.T, dsn string) map[string]string {
	t.Helper()
	rows, err := cvgSQL(t, dsn).Query(`SELECT name, ref FROM s_1.object WHERE retired_seq IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name, ref string
		if err := rows.Scan(&name, &ref); err != nil {
			t.Fatal(err)
		}
		out[name] = ref
	}
	return out
}

// upbUpgrade starts the server of this build on the database and waits, asking for nothing, until the KG is computed anew.
func upbUpgrade(t *testing.T, s *splServer) {
	t.Helper()
	s.irwServer, s.clock = splServe(t, s.args...)
	splWait(t, "the KG is computed after the upgrade", nil, func() bool {
		var left int
		if err := s.db.QueryRow(`SELECT count(*) FROM identity_upgrade`).Scan(&left); err != nil {
			t.Fatal(err)
		}
		return left == 0
	})
}

// upbText is the one value a query gives.
func upbText(t *testing.T, s *splServer, query string) string {
	t.Helper()
	var out string
	if err := s.db.QueryRow(query).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// upbMerges are the merges of the identity history: how many of each cause, and how many of them have no representative record.
const upbMerges = `SELECT COALESCE(string_agg(cause || '=' || n || ' norep=' || norep, ' ' ORDER BY cause), '') FROM (SELECT cause, count(*) n, ` +
	`count(*) FILTER (WHERE rep_hash IS NULL) norep FROM s_1.identity_event WHERE event_kind = 'merge' GROUP BY cause) c`

// [REQ-2058] [REQ-2063]
// A server that starts on a database of beta.3 computes each KG whole once, without being asked: the objects that beta.3 kept apart because a later record gave a key
// of each are one, and so are their processors, each told as a merge, and the run says how many. Two things with two serial numbers stay two: the one object beta.3
// had for b-2 and b-4 is told as split into the two they are. The next start computes
// nothing more.
func TestUpbTheUpgradeFromBeta3MergesWhatTheRecordsHoldTogether(t *testing.T) {
	s := upbRig(t)
	upbBeta3(t, s, nil)
	before := upbNames(t, s.dsn)
	for _, name := range []string{"a-1", "a-2", "a-4", "b-1", "b-4", "b-5", "c-1", "u-1"} {
		if before[name] == "" {
			t.Fatalf("the database of beta.3 has no %s: %v", name, before)
		}
	}
	upbUpgrade(t, s)
	servers := s.splServers(t)
	if len(servers) != 4 || servers["a-1"] != before["a-1"] || servers["a-2"] != before["a-2"] || servers["a-4"] != before["a-4"] || servers["b-2"] == "" {
		t.Errorf("the servers after the upgrade: %v, before %v", servers, before)
	}
	if got := s.mprParents(t); len(got) != 1 || got["c-1"] != before["a-1"] {
		t.Errorf("the one processor of the merged server: %v", got)
	}
	want := "parent_merge=1 norep=0 upgrade=2 norep=0"
	if got := upbText(t, s, upbMerges); got != want {
		t.Errorf("the merges of the identity history: %s, want %s", got, want)
	}
	// the API gives them by their cause, each with the keys the absorbed server had
	a := s.splCall(t, http.MethodGet, "/v1/kgs/main/identity-events?filter[cause][equals]=upgrade", "", "")
	var merges []any
	list, _ := irwAt(a.doc, "data").([]any)
	for _, e := range list {
		if irwAt(e, "kind") == "merge" {
			merges = append(merges, e)
		}
	}
	if a.status != http.StatusOK || len(list) != 4 || len(merges) != 2 || irwAt(merges[0], "absorbed_keys") == nil || irwAt(merges[1], "absorbed_keys") == nil {
		t.Errorf("the merges and splits of the upgrade as the API gives them: %d %s", a.status, a.text)
	}
	if got := upbText(t, s, `SELECT jsonb_path_query_first(jsonb_agg(counts), '$[*].**.upgrade ? (@.merged >= 0)')::text FROM sync_run`); got != `{"split": 2, "merged": 2, "children": 1}` {
		t.Errorf("the summary of the upgrade: %s", got)
	}
	runs := upbText(t, s, `SELECT count(*)::text FROM sync_run`)
	s.stop()
	s.irwServer, s.clock = splServe(t, s.args...)
	s.splRunClean(t, "src_a", "identity_conflict", "source_conflict")
	if got := upbText(t, s, upbMerges); got != want {
		t.Errorf("the merges after another start and a run: %s, want %s", got, want)
	}
	if got := upbText(t, s, `SELECT (count(*) - 1)::text FROM sync_run`); got != runs {
		t.Errorf("another start computed the KG again: %s runs before it, %s and the run of src_a after", runs, got)
	}
}

// [REQ-2012]
// A value that an earlier release lost from an object, while its record is there, comes back with the upgrade.
func TestCvgTheUpgradeFromBeta3BringsBackTheValuesThatWereLost(t *testing.T) {
	s := upbRig(t)
	upbBeta3(t, s, nil)
	// what the earlier release lost: the server shows no name, and the record of src_a gives it
	db := cvgSQL(t, s.dsn)
	res, err := db.Exec(`UPDATE s_1.object SET name = 'lost' WHERE name = 'a-1' AND retired_seq IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("%d objects lost their name", n)
	}
	upbUpgrade(t, s)
	if got := s.splServers(t); got["a-1"] == "" || got["lost"] != "" {
		t.Errorf("the servers after the upgrade: %v", got)
	}
}
