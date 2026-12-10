// Package pgstoreschema holds the tests of adapter.pgstore on PostgreSQL about the query schemas of a KG and how a KG's shape
// is read and extended: the installer and the models of the query schema, what a query reads of a KG of the past, the
// extension of a KG to a model, the opening of a KG by a server that is ahead or behind (ADR-0226). The tests used to be in
// adapter.pgstore; they are here so that each package has a time limit of its own (harness/src/checks/go-cover.ts). What the
// tests share is in adapter.pgstorerig and what they read that the store keeps unexported is in seam.go of adapter.pgstore. The
// package has no production code.
package pgstoreschema
