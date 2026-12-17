package savedquery

import (
	"testing"

	"github.com/ysk6506/praxium/backend/internal/graph"
)

// The code that KGNo puts on a missing KG is the one the graph names, because the answer of a route reads it by that name.
func TestTheCodeOfAMissingKGIsTheOneTheGraphNames(t *testing.T) {
	if CodeKGNotFound != graph.CodeKGNotFound {
		t.Fatalf("savedquery.CodeKGNotFound = %q, graph.CodeKGNotFound = %q", CodeKGNotFound, graph.CodeKGNotFound)
	}
}
