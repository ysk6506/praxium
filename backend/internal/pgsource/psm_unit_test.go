package pgsource

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The values of these tests are made up. Every helper here starts with psm and declares no method.

const (
	psmPass = "psm-pw-0c7e5a2d91" // seventeen bytes
	psmUser = "svc_reader_psm"
)

// psmPlan is the plan of a dataset of the table servers with the natural key asset_id, made without a server.
func psmPlan(t *testing.T) *plan {
	t.Helper()
	doc := `{"version":1,"id":"src_psm","adapter":"postgres","connection":{"host":"db.example.test","database":"inventory","credential":{"secret_id":"sec_psm"}},
	  "datasets":[{"id":"ds_servers","table":"servers","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"owner"},{"name":"note"}]}]}`
	src, err := ingest.ParseAdapterSource(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	pl, err := newPlan(src.Datasets[0])
	if err != nil {
		t.Fatal(err)
	}
	return pl
}

// psmRow is a row of the source as the scan gives it: the record and the text of its key.
func psmRow(key, owner, note string) dbRow {
	return dbRow{doc: map[string]any{"asset_id": key, "owner": owner, "note": note}, keys: []string{key}}
}

// [REQ-744] [REQ-746]
// The masks of a read follow the rule of the HTTP adapter: a row loses the password when it has eight bytes or more and never
// the user name; the words a person reads lose both when they have four bytes or more. The masks print as nothing.
func TestPsmTheMasksOfAReadFollowTheRuleOfTheHTTPAdapter(t *testing.T) {
	short := masksOf(account{user: "abcdefghij", password: "abcdefg"})
	text := "abcdefghij abcdefg"
	if got, hit := short.row.Clean(text); hit || got != text {
		t.Errorf("a password of seven bytes or a user name was taken out of a row: %q", got)
	}
	if got, _ := short.wide.Clean(text); got != "*** ***" {
		t.Errorf("the words: %q", got)
	}
	long := masksOf(account{user: "usr", password: psmPass})
	text = "x-" + psmPass + " usr " + base64.StdEncoding.EncodeToString([]byte(psmPass))
	if got, _ := long.row.Clean(text); got != "x-*** usr ***" {
		t.Errorf("a row: %q", got)
	}
	if got, _ := long.wide.Clean(text); got != "x-*** usr ***" {
		t.Errorf("a user name of three bytes is taken out of the words: %q", got)
	}
	m := masksOf(account{user: psmUser, password: psmPass})
	data, err := json.Marshal(struct{ M secretMasks }{m})
	if err != nil {
		t.Fatal(err)
	}
	asText, _ := m.MarshalText()
	printed := fmt.Sprintf("%v %+v %#v %s %d", m, m, m, m, m) + m.String() + m.GoString() + string(data) + string(asText)
	if strings.Contains(printed, psmPass) || strings.Contains(printed, psmUser) || !strings.Contains(printed, "REDACTED") {
		t.Errorf("the masks print %s", printed)
	}
	var none secretMasks
	if got, hit := none.row.Clean(text); hit || got != text || none.holds(psmPass) {
		t.Error("the masks of no secret take something out")
	}
}

// [REQ-746]
// A password is found as a connection string writes it too: the value of a keyword with its quote and backslash escaped, and
// the password of the user part of a URI, which is neither the escape of a query nor that of a path.
func TestPsmAPasswordIsFoundAsAConnectionStringWritesIt(t *testing.T) {
	pass := `p'a\ss:w@rd+1 x`
	m := masksOf(account{user: psmUser, password: pass})
	for _, c := range []struct{ in, want string }{
		{`host=db.example.test password='p\'a\\ss:w@rd+1 x' dbname=inventory`, `host=db.example.test password='***' dbname=inventory`},
		{`postgresql://svc:p%27a%5Css%3Aw%40rd+1%20x@db.example.test/inventory`, `postgresql://svc:***@db.example.test/inventory`},
		{`postgresql://svc:p%27a%5Css%3Aw%40rd%2B1+x@db.example.test/inventory`, `postgresql://svc:***@db.example.test/inventory`},
		{`plain ` + pass, `plain ***`},
	} {
		if got, hit := m.row.Clean(c.in); !hit || got != c.want {
			t.Errorf("%s: %q", c.in, got)
		}
	}
	if forms := connStringForms(psmPass); len(forms) != 0 {
		t.Errorf("a password that a connection string writes as it is has other shapes: %d", len(forms))
	}
}

// [REQ-746]
// A row loses the password before it is made, so its natural key has the mark where the password was; two keys that differ only
// in the shape of the password become one key, and both rows go on, as the HTTP adapter gives them (the second step tells the
// duplicate). A user name in the data stays. A page whose last key holds the password or the user name goes without its token, and
// one event says so in words that hold no value; the other pages keep theirs.
func TestPsmRowsLoseThePasswordBeforeTheyAreMadeAndTheTokensThatWouldHoldItAreLeft(t *testing.T) {
	pl := psmPlan(t)
	var events []ingest.Event
	r := &Reader{observer: ingest.ObserverFunc(func(e ingest.Event) { events = append(events, e) })}
	var pages []ingest.Page
	f := r.newFlow("src_psm", "ds_servers", func(p ingest.Page, err error) bool {
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, p)
		return true
	})
	f.sess, f.pl = &session{masks: masksOf(account{user: psmUser, password: psmPass})}, pl
	f.w = ingest.NewPageWriter(pl.ds, ingest.PageOptions{MaxRows: 1})
	b64 := base64.StdEncoding.EncodeToString([]byte(psmPass))
	rows := []dbRow{psmRow("a-plain", psmUser, "nothing"), psmRow("web-"+psmPass, psmUser, "dsn postgresql://"+psmUser+":"+psmPass+"@db.example.test/inv"),
		psmRow("web-"+b64, "other", "b64 "+b64), psmRow("z-"+psmUser, psmUser, "x"), psmRow("zz-last", "other", "y")}
	if !f.give(pgsCtx, rows) {
		t.Fatal("the rows were not taken")
	}
	f.w.Finish(f.emit, ingest.Completeness{Complete: true})
	if len(pages) != 5 {
		t.Fatalf("%d pages", len(pages))
	}
	wantKeys := []string{"a-plain", "web-***", "web-***", "z-" + psmUser, "zz-last"}
	for i, p := range pages {
		row := p.Rows[0]
		if row.Key != wantKeys[i] || row.Fields["asset_id"] != wantKeys[i] {
			t.Errorf("page %d: the key %q, the field %q", i, row.Key, row.Fields["asset_id"])
		}
		if strings.Contains(fmt.Sprint(p), psmPass) || strings.Contains(fmt.Sprint(p), b64) {
			t.Errorf("page %d has the password: %+v", i, p)
		}
		if hasToken := len(p.Token) > 0; hasToken != (i == 0) {
			t.Errorf("page %d: token %q", i, p.Token)
		}
	}
	if pages[1].Rows[0].Fields["note"] != "dsn postgresql://"+psmUser+":***@db.example.test/inv" || pages[3].Rows[0].Fields["owner"] != psmUser || f.cleaned != 4 {
		t.Errorf("the rows %+v %+v, %d texts cleaned", pages[1].Rows[0].Fields, pages[3].Rows[0].Fields, f.cleaned)
	}
	left := 0
	for _, e := range events {
		if e.Kind == ingest.EventTokenLeft {
			left++
		}
		if text := fmt.Sprintf("%+v", e); strings.Contains(text, psmPass) || strings.Contains(text, psmUser) || strings.Contains(text, b64) {
			t.Errorf("an event has a value: %s", text)
		}
	}
	if left != 3 {
		t.Errorf("%d events of a token that was left, want 3", left)
	}
	if after, ok := decodeToken(pages[0].Token, pl.fp, 1); !ok || after[0] != "a-plain" {
		t.Errorf("the token of the first page: %v %v", after, ok)
	}
}

// [REQ-746]
// The words of the server an error carries to the person who asked lose the password and the user name; the kind, the class,
// the message and what is under the error stay. An error that has no such words, and one that is not of a source, is as it was.
func TestPsmTheWordsOfTheServerInAnErrorLoseThePasswordAndTheUserName(t *testing.T) {
	m := masksOf(account{user: psmUser, password: psmPass})
	under := errors.New("under")
	se := sourceErr(ingest.SrcRequestRejected, "the source refused the statement of the dataset", under).
		WithDetail(`invalid input syntax for type integer: "pw ` + psmPass + `" of ` + psmUser + ` (position 8)`)
	got, ok := ingest.SourceErrorOf(m.cleanErr(se))
	if !ok || got.Detail != `invalid input syntax for type integer: "pw ***" of *** (position 8)` || got.Message != se.Message ||
		got.Kind != se.Kind || got.Class != se.Class || !errors.Is(got, under) {
		t.Errorf("%+v", got)
	}
	plain := se.WithDetail(`relation "servers" does not exist`)
	for _, e := range []error{plain, sourceErr(ingest.SrcTimeout, "the source did not answer", nil), under} {
		if m.cleanErr(e) != e {
			t.Errorf("an error with nothing to take out was changed: %v", e)
		}
	}
	var gave error
	r := &Reader{}
	f := r.newFlow("src_psm", "ds_servers", func(_ ingest.Page, err error) bool { gave = err; return false })
	f.sess = &session{masks: m}
	f.emit(ingest.Page{}, se)
	if out, ok := ingest.SourceErrorOf(gave); !ok || strings.Contains(out.Detail, psmPass) || strings.Contains(out.Detail, psmUser) {
		t.Errorf("the error a read gives: %+v", gave)
	}
}
