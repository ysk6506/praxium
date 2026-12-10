// Package pgstoremake holds the tests of adapter.pgstore on PostgreSQL about the making and the adjusting of the tables of a KG:
// the ingestion tables and the runs, the execution of the plan of a storage schema, the start of a server over KGs that are
// older, newer or damaged, the move of the values into columns, the locks of the extension and the templates of the test
// databases (ADR-0226). The tests used to be in adapter.pgstore; they are here so that each package has a time limit of its
// own (harness/src/checks/go-cover.ts). What the tests share is in adapter.pgstorerig. The package has no production code.
package pgstoremake
