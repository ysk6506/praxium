package httpsource

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-124] A dataset read after a cursor sends the value in the parameter the definition names (the query, or the body of a POST), and a read
// without a value sends the request as the definition wrote it.
func TestHxsAReadAfterACursorSendsItInTheQueryOrTheBody(t *testing.T) {
	doc := strings.Replace(hsDoc("", "", "", ""), `"records_path":"items"`,
		`"receive_mode":"incremental","incremental":{"cursor":"rack","param":"updated_since"},"records_path":"items"`, 1)
	g := hsNew(t, doc, func(n int, r hsRequest) hsReply {
		return hsJSON(`{"items":[{"serial":"s-1","location":{"rack":"r1"}}]}`)
	})
	if _, err := g.hsRead(ingest.PageOptions{Since: "2026-01-02T03:04:05Z"}); err != nil {
		t.Fatal(err)
	}
	q := g.hsSrv.hsSeen[0].hsQuery()
	if q.Get("updated_since") != "2026-01-02T03:04:05Z" || q.Get("status") != "active" {
		t.Fatalf("the cursor goes beside the query of the definition: %v", q)
	}
	if _, err := g.hsRead(ingest.PageOptions{}); err != nil {
		t.Fatal(err)
	}
	if q := g.hsSrv.hsSeen[1].hsQuery(); q.Has("updated_since") {
		t.Fatalf("a read that is not after a cursor asks with none: %v", q)
	}
	if g.hsDef.Datasets[0].Request.Query["updated_since"] != "" {
		t.Fatal("the definition is not changed by a read")
	}

	post := strings.Replace(hsDoc("", `{"method":"POST","path":"/search","body":{"status":"active"}}`, "", ""), `"records_path":"items"`,
		`"receive_mode":"incremental","post_reads":true,"incremental":{"cursor":"rack","param":"since","in":"body"},"records_path":"items"`, 1)
	g = hsNew(t, post, func(n int, r hsRequest) hsReply { return hsJSON(`{"items":[]}`) })
	if _, err := g.hsRead(ingest.PageOptions{Since: "41"}); err != nil {
		t.Fatal(err)
	}
	if body := g.hsSrv.hsSeen[0].hsBody; !strings.Contains(body, `"since":"41"`) || !strings.Contains(body, `"status":"active"`) {
		t.Fatalf("the cursor goes in the body: %s", body)
	}
}
