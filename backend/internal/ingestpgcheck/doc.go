// Package ingestpgcheck holds the end-to-end checks of the new ingestion flow on PostgreSQL (ADR-0086 decision 34,
// ADR-0131): files made from the generated world are read by the file adapter of the new flow (filesource.PageSource)
// into a KG of the PostgreSQL store through the runner of core.ingest (Flow) and the record of the runs of
// adapter.pgingest, and the KG is held to the one the development loader makes from the same world, to the state hash the
// old pipeline gave for the same files (frozen), and to what a run over the same files again, a changed row, a row that is
// gone, a row with a problem and a flawed file give. Units above the storage port may not import an adapter, so these
// checks live here. The package has no production code.
package ingestpgcheck
