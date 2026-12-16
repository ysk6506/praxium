// Package duplicates finds the objects of a KG that are probably one thing seen by two paths of collection and keeps the decisions of
// people about them (ADR-0242). It judges with the equivalence table of the model (model.IdentityJudge), looks for the objects that share a
// value with a changed object through an index port, and keeps its result in a store port of its own: a candidate is a guess, so it is
// never written to the KG as a link. The unit reads the KG through the ports of core.graph and imports no adapter.
package duplicates
