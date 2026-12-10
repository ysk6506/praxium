// Package pgingestrun holds the tests of the run on PostgreSQL that are about more than one step or about the steps after the
// making of the objects and the links: the contexts, the isolation of what a run changes, the difference to the KG, the
// cleaning, the safeguards, the hold of a row, the incremental read, the pinned revision of a source, the ranks and the order
// of the sources, the problems of the records, the census of a run and the run as a whole (ADR-0226). The tests used to be in
// adapter.pgingest; they are here so that each package has a time limit of its own (harness/src/checks/go-cover.ts). What the
// tests share is in adapter.pgingestrig. The package has no production code.
package pgingestrun
