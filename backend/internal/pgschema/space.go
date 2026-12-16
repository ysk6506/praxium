package pgschema

import "strings"

// Space is where the tables of a run are (ADR-0245). A run of a source works in the tables of a KG, which are of two kinds: the work tables, which
// one computation fills and empties (the staged rows of a source, the tables of the computation and the difference), and the others, which keep what the
// KG knows (the objects, the links, the raw records, what the records asked to find). A real run has both in the schema of the KG. A trial ingest
// has its work tables in a schema of its own and reads the others of the KG, so that it computes as a run does and writes nothing of the KG.
//
// Work is the schema of the work tables, empty for the schema of the KG. Ledger is the schema of the record of runs (the tables of the sources and
// of the runs that have no schema in their statements): empty for the one the connection is set to. A statement names the tables of a KG by Ref.
type Space struct {
	KGNo   int64
	Work   string
	Ledger string
}

// SpaceOf is the space of a real run of the KG: every table is in the schema of the KG.
func SpaceOf(kgNo int64) Space { return Space{KGNo: kgNo} }

// KGSchema is the schema of the KG.
func (sp Space) KGSchema() string { return SchemaName(sp.KGNo) }

// WorkSchema is the schema of the work tables.
func (sp Space) WorkSchema() string {
	if sp.Work != "" {
		return sp.Work
	}
	return sp.KGSchema()
}

// Ref is the name of a table of the space, with its schema, quoted, for a statement that reads or writes it.
func (sp Space) Ref(table string) string { return Qualified(sp.schemaOf(table), table) }

func (sp Space) schemaOf(table string) string {
	if IsWorkTable(table) {
		return sp.WorkSchema()
	}
	return sp.KGSchema()
}

var workTables = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range append(ComputeTables(), ReceiveTables()...) {
		m[t] = true
	}
	return m
}()

// IsWorkTable says whether a table (or the partition of a source of one) is a work table.
func IsWorkTable(table string) bool {
	if workTables[table] {
		return true
	}
	if i := strings.LastIndex(table, "_p"); i > 0 {
		return workTables[table[:i]] && table[i+2:] != ""
	}
	return false
}
