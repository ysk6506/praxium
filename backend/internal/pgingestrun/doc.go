// Package pgingestrun holds the tests of the flow of a run on PostgreSQL that follow the making of the objects and the
// links: the isolation of what a run changes, the difference to the KG, the cleaning, the safeguards and the marks of a source,
// the run as a whole (flow, resume, contexts, guards, problems, derived reasons, the second source), and the checks on the
// sources of a KG in order (ADR-0226). The tests used to be in adapter.pgingest; they are here so that each package has a time
// limit of its own (harness/src/checks/go-cover.ts). What the tests share is in adapter.pgingestrig. The package has no
// production code.
package pgingestrun
