// Package pgduplicates keeps the duplicates of core.duplicates on PostgreSQL (ADR-0242, migration 0033 of adapter.pgconn): the candidates and the state of the
// scan in their tables, and the index that finds the objects that share a value with an object in the tables of the KG, through the indexes of the types and
// of the identifiers. It implements the ports of core.duplicates and nothing else: it reads the tables of a KG and writes none of them.
package pgduplicates
