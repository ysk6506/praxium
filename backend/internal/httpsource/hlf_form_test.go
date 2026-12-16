package httpsource

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The tests of the body of a dataset request that is written as a form (ADR-0239). Every helper here begins with hlf.

// [REQ-1440]
// A POST that takes a form only: the names and the values of the body are a form, a list sends its name once for each value, a
// number and a boolean are their JSON text, the page parameters go in the form as names, and a value of a secret that needs the
// escapes of a form is found by the masking in the form it was sent in.
func TestHlfAFormBodyIsSentAsAFormWithListsAndThePageParameters(t *testing.T) {
	auth := `{"kind":"custom","credential":{"secret_id":"sec_weird"}}`
	body := `{"search":"index=audit","token":"{{credential.token}}","count":5,"flag":true,"index":["a","b c"]}`
	pager := `{"kind":"page","page_param":"page","size_param":"size","size":2,"first_page":1,"params_in":"body"}`
	request := `{"method":"POST","path":"/export","format":"form","body":` + body + `}`
	doc := strings.Replace(hsDoc(auth, request, pager, ""), `"records_path":"items"`, `"post_reads":true,"records_path":"items"`, 1)
	g := hsNew(t, doc, func(n int, r hsRequest) hsReply {
		if n == 1 {
			return hsJSON(`{"items":` + hsRecords(0, 2) + `}`)
		}
		return hsJSON(`{"items":[]}`)
	})
	hxaAdd(t, g, "sec_weird", secrets.KindToken, map[string]string{"token": hxaWeird})
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil || len(hsSerials(pages)) != 2 {
		t.Fatalf("rows %d: %v", len(hsSerials(pages)), err)
	}
	if len(g.hsSrv.hsSeen) != 2 {
		t.Fatalf("%d requests", len(g.hsSrv.hsSeen))
	}
	first, second := g.hsSrv.hsSeen[0], g.hsSrv.hsSeen[1]
	if first.hsMethod != "POST" || first.hsFirst("Content-Type") != "application/x-www-form-urlencoded" {
		t.Errorf("the request: %s %q", first.hsMethod, first.hsFirst("Content-Type"))
	}
	got, err := url.ParseQuery(first.hsBody)
	if err != nil {
		t.Fatalf("the body is no form: %v", err)
	}
	want := url.Values{"search": {"index=audit"}, "token": {hxaWeird}, "count": {"5"}, "flag": {"true"}, "index": {"a", "b c"}, "page": {"1"}, "size": {"2"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the form %v, want %v", got, want)
	}
	if next, _ := url.ParseQuery(second.hsBody); next.Get("page") != "2" || next.Get("token") != hxaWeird {
		t.Errorf("the second form %v", next)
	}
	hxaNoLeak(t, "the events", g.hsEvents, hxaWeird)
	if found := hxaLeaks(strings.Join([]string{first.hsURL, second.hsURL}, " "), hxaWeird); len(found) > 0 {
		t.Errorf("the address holds a value of the secret: %v", found)
	}
}
