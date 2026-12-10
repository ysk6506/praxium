// Package pgstoreapply holds the tests of adapter.pgstore on PostgreSQL about the deleting and the making of a KG, the writing of its
// chunks and the reading of its sources (ADR-0226). The tests used to be in adapter.pgstore; they are here so that each
// package has a time limit of its own (harness/src/checks/go-cover.ts). What the tests share is in adapter.pgstorerig. The package has
// no production code.
package pgstoreapply
