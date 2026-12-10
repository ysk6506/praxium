// Package pgingestrig is the part of the tests of adapter.pgingest that more than one package of tests shares (ADR-0226): the
// test server and the stores opened on it, the source and the mapping the tests start from, and the helpers of the steps of the
// flow. The tests are in pgingestmake, pgingestrun and pgingestmeasure so that each has a time limit of its own, and a
// package of tests reaches another only through code that is not a test file. Only tests import this package. It takes the
// test as a TB, since production code does not import "testing".
package pgingestrig
