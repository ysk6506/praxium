// Package alert is the alerts of the data observability (ADR-0013 decisions 5, 11 and 13, ADR-0216): the rules of a closed list of kinds, the
// grouping of what goes wrong by its root cause into one issue whose id follows from the root cause (so that it comes back as the same issue with the
// next recurrence number), the state of an issue (open, resolved, acknowledged, silenced) kept in a Store, the hand-over to the owner of a route as a
// webhook that is tried again and never sent twice, and the heartbeat that tells the outside that the way alerts go is alive.
//
// What an alert reads is the transitions of the health that core.observe keeps, in the order of their numbers, from a cursor that is kept with what it
// made, so that a restart neither misses a transition nor makes an alert twice. Nothing here reads a KG or holds a value of a source: an alert is made of
// ids of the definitions, codes and numbers.
package alert
