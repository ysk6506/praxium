// Package pgstorerig is the part of the tests of adapter.pgstore that more than one package of tests shares (ADR-0226): the
// helpers that open a store on the test server, make a KG and read the schemas of a KG. The tests are in pgstoreschema and
// pgstoremake so that each package has a time limit of its own, and a package of tests reaches another only through code that
// is not a test file. Only tests import this package. It takes the test as a TB, since production code does not import
// "testing".
package pgstorerig
