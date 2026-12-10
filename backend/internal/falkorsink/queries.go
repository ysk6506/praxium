package falkorsink

import "strings"

// The queries of the export, each in one place: the exporter sends them, the check of a server (check.go) sends the same ones, and the
// fake knows them by their shape. A label or a relationship type is a name of the model, checked and in backticks.

// indexListQuery lists the indexes of a graph. It is read to learn whether an index is there; the words of an error never are.
const indexListQuery = "CALL db.indexes()"

// indexQuery makes the index of a property of the nodes of a label (a name with a dot is in backticks).
func indexQuery(label, prop string) string {
	if strings.Contains(prop, ".") {
		prop = "`" + prop + "`"
	}
	return "CREATE INDEX FOR (n:" + label + ") ON (n." + prop + ")"
}

// nodeSetQuery writes nodes of a label by their ids; the labels of the ancestors of the type, when it has any, are set on the node too.
func nodeSetQuery(label string, ancestors ...string) string {
	q := "UNWIND $rows AS r MERGE (n:" + label + " {" + propID + ": r.id}) SET n = r.props"
	if len(ancestors) > 0 {
		q += " SET n:" + strings.Join(ancestors, ":")
	}
	return q
}

func nodeDeleteQuery(label string) string {
	return "UNWIND $rows AS r MATCH (n:" + label + " {" + propID + ": r.id}) DETACH DELETE n"
}

func relSetQuery(src, dst, label string) string {
	return "UNWIND $rows AS r MATCH (a:" + src + " {" + propID + ": r.src}), (b:" + dst + " {" + propID + ": r.dst}) MERGE (a)-[e:" + label + " {" + propID + ": r.id}]->(b) SET e = r.props"
}

func relDeleteQuery(src, dst, label string) string {
	return "UNWIND $rows AS r MATCH (a:" + src + " {" + propID + ": r.src})-[e:" + label + " {" + propID + ": r.id}]->(b:" + dst + " {" + propID + ": r.dst}) DELETE e"
}
