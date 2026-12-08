package httpsource

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// The practical fixes of the HTTP source (ADR-0171), read against a fake source: the pagination in the body of a POST, a column with a
// constant value, [?name=value] in the path of a column, and the error of a JSON-RPC answer that has a status of success.

func hpfPost(pagination, body string) string {
	doc := hsDoc("", `{"method":"POST","path":"/rpc","body":`+body+`}`, pagination, "")
	doc = strings.Replace(doc, `"records_path":"items"`, `"records_path":"result.items","post_reads":true`, 1)
	return doc
}

// hpfRPC answers the request of a JSON-RPC call that asks for the page params.page of params.size records of total.
func hpfRPC(total int) func(int, hsRequest) hsReply {
	return func(_ int, r hsRequest) hsReply {
		var call struct {
			Params struct {
				Page, Size, Offset int
				Status             string
			}
		}
		call.Params.Page = -1
		if err := json.Unmarshal([]byte(r.hsBody), &call); err != nil || r.hsQuery().Has("page") {
			return hsStatus(400)
		}
		first := call.Params.Page * call.Params.Size
		if call.Params.Page < 0 {
			first = call.Params.Offset
		}
		end := min(first+call.Params.Size, total)
		return hsJSON(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"items":%s,"total":%d}}`, hsRecords(min(first, end), end), total))
	}
}

// [REQ-1171]
func TestPagesAndOffsetsAreSentInTheBodyOfAPostAtThePathsTheDefinitionNamesAndTheQueryHasNone(t *testing.T) {
	const body = `{"jsonrpc":"2.0","id":1,"method":"servers.list","params":{"status":"active"}}`
	for name, pagination := range map[string]string{
		"page":   `{"kind":"page","params_in":"body","page_param":"params.page","size_param":"params.size","size":4,"first_page":0,"total_path":"result.total"}`,
		"offset": `{"kind":"offset","params_in":"body","offset_param":"params.offset","size_param":"params.size","size":4,"total_path":"result.total"}`,
	} {
		t.Run(name, func(t *testing.T) {
			g := hsNew(t, hpfPost(pagination, body), hpfRPC(10))
			pages, err := g.hsRead(ingest.PageOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := hsSerials(pages); strings.Join(got, ",") != strings.Join(hsWant(0, 10), ",") || !hsLast(t, pages).End.Complete {
				t.Fatalf("rows %v", got)
			}
			if len(g.hsSrv.hsSeen) != 3 {
				t.Fatalf("%d requests", len(g.hsSrv.hsSeen))
			}
			for i, r := range g.hsSrv.hsSeen {
				var sent map[string]any
				if err := json.Unmarshal([]byte(r.hsBody), &sent); err != nil {
					t.Fatal(err)
				}
				params, _ := sent["params"].(map[string]any)
				if sent["method"] != "servers.list" || sent["jsonrpc"] != "2.0" || params["status"] != "active" || params["size"] != float64(4) {
					t.Fatalf("what the definition wrote is not kept, or the size is not a number: %s", r.hsBody)
				}
				if got := params["page"]; name == "page" && got != float64(i) {
					t.Fatalf("page of the request %d: %v", i, got)
				}
				if got := params["offset"]; name == "offset" && got != float64(i*4) {
					t.Fatalf("offset of the request %d: %v", i, got)
				}
				if r.hsMethod != "POST" || strings.Contains(r.hsURL, "?") {
					t.Fatalf("%s %s", r.hsMethod, r.hsURL)
				}
			}
		})
	}
}

// [REQ-1172]
func TestAColumnWithAConstantValueIsInEveryRowWhateverTheRecordsHold(t *testing.T) {
	doc := strings.Replace(hsDoc("", "", hsPageKind(4, 1, true), ""), `{"name":"rack","paths":["location.rack"]}`,
		`{"name":"rack","paths":["location.rack"]},{"name":"vendor","value":"acme"}`, 1)
	g := hsNew(t, doc, hsAPI(ingest.PagePage, 6, 4, 1))
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range pages {
		for _, r := range p.Rows {
			n++
			if r.Fields["vendor"] != "acme" || r.Fields["serial"] == "" {
				t.Fatalf("%+v", r.Fields)
			}
		}
	}
	if n != 6 {
		t.Fatalf("%d rows", n)
	}
}

// [REQ-1176]
func TestAColumnReadsThePropertyOfAListOfNamesAndValuesAndTwoOfTheSameNameIsAnUnreadableLine(t *testing.T) {
	doc := strings.Replace(hsDoc("", "", "", ""), `{"name":"rack","paths":["location.rack"]}`,
		`{"name":"ip","paths":["property[?name=summary|guest|ipAddress].value"]}`, 1)
	answer := `{"items":[` +
		`{"serial":"a","property":[{"name":"summary|guest|ipAddress","value":"10.0.0.1"},{"name":"x","value":"1"}]},` +
		`{"serial":"b","property":[{"name":"x","value":"1"}]},` +
		`{"serial":"c","property":[{"name":"summary|guest|ipAddress","value":"10.0.0.2"},{"name":"summary|guest|ipAddress","value":"10.0.0.3"}]}]}`
	g := hsNew(t, doc, func(int, hsRequest) hsReply { return hsJSON(answer) })
	pages, err := g.hsRead(ingest.PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	unreadable := 0
	for _, p := range pages {
		for _, r := range p.Rows {
			got[r.Fields["serial"]] = r.Fields["ip"]
		}
		for _, u := range p.Unreadable {
			unreadable++
			if !strings.HasPrefix(u.Reason, ingest.ReasonAmbiguousPath) || strings.Contains(u.Reason, "10.0.0") {
				t.Errorf("the reason: %s", u.Reason)
			}
		}
	}
	if len(got) != 2 || got["a"] != "10.0.0.1" || got["b"] != "" || unreadable != 1 {
		t.Fatalf("rows %v, %d unreadable", got, unreadable)
	}
}

// [REQ-1174]
func TestAnErrorOfAJSONRPCAnswerThatSaysTheCredentialsWereRefusedIsAnAuthFailureAndAnyOtherIsARejectedRequest(t *testing.T) {
	for name, tc := range map[string]struct{ error, kind, shown string }{
		"words":          {`{"code":-32001,"message":"Unauthorized: the token has expired"}`, ingest.SrcAuthFailed, "(code -32001)"},
		"a code of HTTP": {`{"code":403,"message":"nope"}`, ingest.SrcAuthFailed, "(code 403)"},
		"permission":     {`{"code":-32000,"message":"Permission denied for this account"}`, ingest.SrcAuthFailed, "(code -32000)"},
		"other":          {`{"code":-32602,"message":"Invalid params: serial 10.9.8.7"}`, ingest.SrcRequestRejected, "(code -32602)"},
	} {
		t.Run(name, func(t *testing.T) {
			g := hsNew(t, hsDoc("", "", "", ""), func(int, hsRequest) hsReply {
				return hsJSON(`{"jsonrpc":"2.0","id":1,"error":` + tc.error + `}`)
			})
			_, err := g.hsRead(ingest.PageOptions{})
			se, ok := ingest.SourceErrorOf(err)
			if !ok || se.Kind != tc.kind || !strings.Contains(se.Message, tc.shown) {
				t.Fatalf("%v", err)
			}
			if strings.Contains(err.Error(), "expired") || strings.Contains(err.Error(), "10.9.8.7") || strings.Contains(err.Error(), "nope") {
				t.Fatalf("the message of the source is in the words: %v", err)
			}
		})
	}
	// an answer with no records and no error object is what it was: the records are not where the definition says
	g := hsNew(t, hsDoc("", "", "", ""), func(int, hsRequest) hsReply { return hsJSON(`{"jsonrpc":"2.0","id":1,"result":{}}`) })
	if _, err := g.hsRead(ingest.PageOptions{}); err == nil || !strings.Contains(err.Error(), "records_path") {
		t.Fatalf("%v", err)
	}
}
