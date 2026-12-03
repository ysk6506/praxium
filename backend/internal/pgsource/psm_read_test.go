package pgsource

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// psmServers makes the table servers of the test source: a key that holds the password, a key that holds it in base64 (the two
// become one key), a key that holds the user name, and the user name and a connection string of the source in the data.
func psmServers(r *pgsRig) {
	r.t.Helper()
	b64 := base64.StdEncoding.EncodeToString([]byte(r.pass))
	r.exec(`CREATE TABLE servers (asset_id text primary key, owner text, note text)`)
	r.exec(`INSERT INTO servers VALUES ('a-plain', $1, 'nothing'), ('m-' || $2, $1, 'dsn postgresql://' || $1 || ':' || $2 || '@db.example.test/inv'),
	  ('m-' || $3, 'other', 'b64 ' || $3), ('t-' || $1, $1, 'x'), ('zz-last', 'other', 'y')`, r.user, r.pass, b64)
}

// psmRowOf is the first row whose note begins with the text (the order of the two keys that hold the password is the collation's).
func psmRowOf(rows []ingest.Row, note string) ingest.Row {
	for _, row := range rows {
		if strings.HasPrefix(row.Fields["note"], note) {
			return row
		}
	}
	return ingest.Row{}
}

// psmNoValue fails when a text holds one of the values.
func psmNoValue(t *testing.T, what, text string, values ...string) {
	t.Helper()
	for _, v := range values {
		if strings.Contains(text, v) {
			t.Errorf("%s holds a value of the secret (%d bytes)", what, len(v))
		}
	}
}

// [REQ-744] [REQ-746]
// A read of a real source takes the password of its account out of every row before the row is made: the keys that held it hold
// the mark (two of them become one key, and both rows go on), the user name in the data stays, the pages whose last key held the
// password or the user name go without their token and one event says so each time, and the other tokens resume the read. The
// preview shows the same rows and says it left something out; the check reads the first page.
func TestPsmAReadTakesThePasswordOutOfTheRowsKeysAndTokensOfARealSource(t *testing.T) {
	r := pgsNewRig(t)
	psmServers(r)
	b64 := base64.StdEncoding.EncodeToString([]byte(r.pass))
	rd, ds := r.one(pgsDS("ds_servers", pgsTable("servers"), "asset_id", "asset_id", "owner", "note"), "")
	res := pgsRead(rd, ds, ingest.PageOptions{MaxRows: 1})
	if res.err != nil || len(res.pages) != 5 {
		t.Fatalf("%d pages, %v", len(res.pages), res.err)
	}
	if got := strings.Join(res.keys(), " "); got != "a-plain m-*** m-*** t-"+r.user+" zz-last" {
		t.Errorf("the keys %s", got)
	}
	for i, p := range res.pages {
		psmNoValue(t, fmt.Sprintf("page %d", i), fmt.Sprint(p), r.pass, b64)
		if hasToken := len(p.Token) > 0; hasToken != (i == 0) {
			t.Errorf("page %d: token %q", i, p.Token)
		}
	}
	dsn, user := psmRowOf(res.rows(), "dsn "), psmRowOf(res.rows(), "x")
	if dsn.Fields["note"] != "dsn postgresql://"+r.user+":***@db.example.test/inv" || dsn.Fields["owner"] != r.user || user.Fields["owner"] != r.user {
		t.Errorf("the rows %+v %+v", dsn.Fields, user.Fields)
	}
	left := 0
	for _, e := range r.eventsSeen() {
		if e.Kind == ingest.EventTokenLeft {
			left++
		}
		psmNoValue(t, "an event", fmt.Sprintf("%+v", e), r.pass, b64, r.user)
	}
	if left != 3 {
		t.Errorf("%d events of a page without its token, want 3", left)
	}
	more := pgsRead(rd, ds, ingest.PageOptions{MaxRows: 1, Resume: res.pages[0].Token})
	if more.err != nil || strings.Join(more.keys(), " ") != "m-*** m-*** t-"+r.user+" zz-last" {
		t.Errorf("the read from the token of the first page: %v %v", more.keys(), more.err)
	}
	pv, err := rd.Preview(pgsCtx, pgsSourceID, ds, ingest.PreviewOptions{MaxPages: 1, MaxRows: 10})
	if err != nil || len(pv.Pages) != 1 || len(pv.Pages[0].Rows) != 5 || !pv.Masked {
		t.Fatalf("the preview: %+v %v", pv, err)
	}
	psmNoValue(t, "the preview", fmt.Sprint(pv), r.pass, b64)
	if got := psmRowOf(pv.Pages[0].Rows, "dsn "); got.Key != "m-***" || got.Fields["owner"] != r.user || got.Fields["note"] != dsn.Fields["note"] {
		t.Errorf("the preview shows other rows than a read: %+v", got)
	}
	if res := rd.Check(pgsCtx, pgsSourceID, ds); res.Kind != ingest.CheckOK || res.Rows != 5 {
		t.Errorf("the check: %+v", res)
	}
}

// [REQ-746]
// The words of the server that an error carries to the person who asked lose the password and the user name, whether the
// statement fails on a row (a read and a preview) or when it is described (the start of a read): the kind and the message are
// those of the failure, and the mark stands where the value was.
func TestPsmTheServerSentenceOfAnErrorHasNoValueOfTheSecret(t *testing.T) {
	r := pgsNewRig(t)
	psmServers(r)
	r.exec(`UPDATE servers SET note = 'pw ' || $1 WHERE asset_id = 'a-plain'`, r.pass)
	for _, c := range []struct{ stmt, want string }{
		{`SELECT asset_id, note::int AS n FROM servers WHERE asset_id = 'a-plain'`, `"pw ***"`},
		{`SELECT asset_id, owner::int AS n FROM servers WHERE asset_id = 'a-plain'`, `"***"`},
		{`SELECT asset_id, 1 AS n FROM "t_` + r.user + `"`, `"t_***"`},
	} {
		rd, ds := r.one(pgsDS("ds", pgsSQL(c.stmt), "asset_id", "asset_id", "n"), "")
		res := pgsRead(rd, ds, ingest.PageOptions{})
		_, perr := rd.Preview(pgsCtx, pgsSourceID, ds, ingest.PreviewOptions{})
		for _, err := range []error{res.err, perr} {
			se := pgsSrcErr(t, err, ingest.SrcRequestRejected)
			if !strings.Contains(se.Detail, c.want) || !strings.HasPrefix(se.Message, "the source refused the statement of the dataset") {
				t.Errorf("%s: %q, %q", c.stmt, se.Detail, se.Message)
			}
			psmNoValue(t, "the error", fmt.Sprintf("%v %+v %s %s", err, err, se.Message, se.Detail), r.pass, r.user)
		}
	}
}
