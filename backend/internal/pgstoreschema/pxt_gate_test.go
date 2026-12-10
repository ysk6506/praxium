package pgstoreschema

import (
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// pxtAttr is an attribute of a row that a source gave.
func pxtAttr(v any) graph.Attr {
	return graph.Attr{Value: v, Grade: model.GradeFact, Basis: model.BasisConfigured, SourceTime: "2030-01-01T00:00:00Z", SourceRef: "pxt"}
}
