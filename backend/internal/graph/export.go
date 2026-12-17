package graph

import (
	"context"
	"time"
)

// ExportState is how the copy of a KG into a graph of another store (FalkorDB, ADR-0172) stands: the change number the copy holds and
// how the last try went. The KG is the truth (ADR-0006); a copy that fell behind is caught up by the next try, so a failure here never
// fails an apply.
type ExportState struct {
	// Loaded says that the copy holds the KG as it was at Generation and Seq; it is false until a whole load went through.
	Loaded     bool
	Generation int
	Seq        int64
	// OK is whether the last try went through; Code says why not.
	OK   bool
	Code string
	// Cause is the words of why the last try failed, taken out of the shapes of a secret (ADR-0250); empty when it went through or the cause is not known.
	Cause string
	// Full says that the last try loaded the KG whole. Nodes, Relations and Removed are what it wrote.
	Full      bool
	Nodes     int64
	Relations int64
	Removed   int64
	// Graph is the name of the graph in the store; At the time of the last try.
	Graph string
	At    time.Time
}

// ExportKeeper keeps the ExportState of each KG and target (where the copy goes), next to the KG it describes.
type ExportKeeper interface {
	// ExportState is the state kept for the KG and the target, and whether there is one.
	ExportState(ctx context.Context, kg KGID, target string) (ExportState, bool, error)
	// KeepExport keeps the state.
	KeepExport(ctx context.Context, kg KGID, target string, s ExportState) error
}
