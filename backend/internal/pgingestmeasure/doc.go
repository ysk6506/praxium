// Package pgingestmeasure holds the tests of adapter.pgingest that measure: what a statement of a step reads from the registry
// and from the records goes with the records and not with the size of the KG, and the plan the planner chooses with the
// statistics a run gives it (ADR-0120, ADR-0121). They run one at a time, as before (PgiSerial), because the plans come from
// the statistics that ANALYZE and the autovacuum make, so the package is long and has its own time limit (ADR-0226). What
// the tests share is in adapter.pgingestrig. The package has no production code.
package pgingestmeasure
