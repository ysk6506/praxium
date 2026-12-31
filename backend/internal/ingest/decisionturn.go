package ingest

// The turn that computes again what a changed decision is about (ADR-0266 decisions 6 and 7) is a run of its own kind: it reads no source and borrows the run of
// none. It is kept in the record of runs as the run of a source no definition can have (an id has no dot), so that it waits for the gate of the KG like any run
// while every source may have a run of its own that is not over.

// DecisionSourceID is the source of the runs of the decisions.
const DecisionSourceID = "praxium.decisions"

// DecisionPlan is the plan of that source: no dataset and no feed, of the model of the plan it goes with.
func DecisionPlan(like *Plan) *Plan {
	return &Plan{Source: Source{ID: DecisionSourceID}, reg: like.reg, contexts: true}
}
