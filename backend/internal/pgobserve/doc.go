// Package pgobserve keeps the rows of core.observe on PostgreSQL (ADR-0203, migration 0023 of adapter.pgconn): the metric points, the health of the
// resources with its transitions, and the judgements of the objectives. It implements core.observe's Store and nothing else.
package pgobserve
