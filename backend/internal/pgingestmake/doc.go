// Package pgingestmake holds the tests of the steps of the new ingestion flow that make the objects and the links on
// PostgreSQL: the comparison of the raw records, the identification, the expansion, the computation of the objects and of the
// links, the order of the sources and the ranks, the derived datasets and the mapping over several sources, and what each of
// them gives against the frozen results of the old pipeline (ADR-0226). The tests used to be in adapter.pgingest; they are here
// so that the package of the unit and each of these packages has a time limit of its own (harness/src/checks/go-cover.ts).
// What the tests share (the test server, the source and the mapping they start from, the helpers of each step) is in
// adapter.pgingestrig. The package has no production code.
package pgingestmake
