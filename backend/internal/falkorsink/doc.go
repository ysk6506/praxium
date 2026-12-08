// Package falkorsink copies the current state of a KG into a FalkorDB graph (ADR-0172). The KG stays in PostgreSQL (ADR-0006): the graph is a
// copy that a person chosen store receives, so that it can be read with Cypher. The unit holds the small RESP client FalkorDB is reached
// with (no module is added), the Cypher parameters and names, and the Exporter that loads a KG whole or the changes after the change
// number it last loaded. It reads the KG through the storage port of core.graph and the model; where the change number is kept comes in
// through the Cursors port, so that the unit knows no database.
package falkorsink
