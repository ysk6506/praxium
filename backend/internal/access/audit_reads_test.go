package access

import (
	"context"
	"strings"
	"testing"
)

// [REQ-186]
// The reads of a line are names of the model, each once and in order; a name that is not a name is left out; a read that touches too much is cut; the
// line gives them back as it was written and as the database returns them (JSON).
func TestReadsOfALineAreCleanBoundedAndComeBack(t *testing.T) {
	got := ReadsDetail([]TypeRead{
		{Type: "PhysicalServer", Attributes: []string{"name", "model", "name", "bad\nname", ""}},
		{Type: "Rack"},
		{Type: "PhysicalServer", Attributes: []string{"serial"}},
		{Type: "evil\ttype"},
	})
	back := ParseReads(map[string]any{ReadsKey: got})
	if len(back) != 2 || back[0].Type != "PhysicalServer" || strings.Join(back[0].Attributes, ",") != "model,name,serial" || back[1].Type != "Rack" || len(back[1].Attributes) != 0 {
		t.Fatalf("the reads: %+v", back)
	}
	if ReadsDetail(nil) != nil || ReadsDetail([]TypeRead{{Type: " "}}) != nil {
		t.Errorf("nothing read is no member")
	}
	var many []TypeRead
	for i := 0; i < MaxReadTypes+10; i++ {
		many = append(many, TypeRead{Type: strings.Repeat("T", 5) + string(rune('a'+i%26)) + strings.Repeat("x", i)})
	}
	if n := len(ReadsDetail(many)); n != MaxReadTypes {
		t.Errorf("the types are cut at %d: %d", MaxReadTypes, n)
	}
	// the shape the database gives back: lists of any
	jsonLike := map[string]any{ReadsKey: []any{map[string]any{"type": "Rack", "attributes": []any{"name", 7, "site"}}, "x", map[string]any{"attributes": []any{"a"}}}}
	if back = ParseReads(jsonLike); len(back) != 1 || back[0].Type != "Rack" || len(back[0].Attributes) != 2 {
		t.Errorf("JSON shape: %+v", back)
	}
}

// [REQ-189]
// A window of the record is read page by page: BeforeSeq picks the lines below a number, so that a long window needs no more than a page at a time.
func TestTheRecordIsReadPageByPageWithBeforeSeq(t *testing.T) {
	log := NewMemoryAuditLog(0, nil)
	for i := 0; i < 7; i++ {
		_ = log.Append(context.Background(), AuditEntry{Actor: "ada", Action: ActionRESTRead, Outcome: OutcomeOK})
	}
	first, _ := log.Query(context.Background(), AuditQuery{Action: ActionRESTRead, Limit: 3})
	second, _ := log.Query(context.Background(), AuditQuery{Action: ActionRESTRead, Limit: 3, BeforeSeq: first[len(first)-1].Seq})
	third, _ := log.Query(context.Background(), AuditQuery{Action: ActionRESTRead, Limit: 3, BeforeSeq: second[len(second)-1].Seq})
	if len(first) != 3 || len(second) != 3 || len(third) != 1 || first[0].Seq != 7 || second[0].Seq != 4 || third[0].Seq != 1 {
		t.Fatalf("pages: %d %d %d", len(first), len(second), len(third))
	}
}
