package falkorsink

// The queries of the export, each in one place: the exporter sends them, the check of a server (check.go) sends the same ones, and the
// fake knows them by their shape. A label or a relationship type is a name of the model, checked and in backticks.

// indexListQuery lists the indexes of a graph. It is read to learn whether an index is there; the words of an error never are.
const indexListQuery = "CALL db.indexes()"

func indexQuery(label string) string {
	return "CREATE INDEX FOR (n:" + label + ") ON (n." + propID + ")"
}

func nodeSetQuery(label string) string {
	return "UNWIND $rows AS r MERGE (n:" + label + " {" + propID + ": r.id}) SET n = r.props"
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
