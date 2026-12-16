package pgschema

import "strings"

// Space is where the tables of a run are (ADR-0245). A run of a source works in the tables of a KG, which are of two kinds: the work tables, which
// one computation fills and empties (the staged rows of a source, the tables of the computation and the difference), and the others, which keep what the
// KG knows (the objects, the links, the raw records, what the records asked to find). A real run has both in the schema of the KG. A trial ingest
// has its work tables in a schema of its own and reads the others of the KG, so that it computes as a run does and writes nothing of the KG.
//
// Work is the schema of the work tables, empty for the schema of the KG. Mirror is the schema the other tables are read through, empty for the
// schema of the KG itself: a trial reads the KG through a schema of views that refuse a write. Ledger is the schema of the record of runs (the tables of the sources and
// of the runs that have no schema in their statements): empty for the one the connection is set to. A statement names the tables of a KG by Ref.
type Space struct {
	KGNo   int64
	Work   string
	Mirror string
	Ledger string
}

// SpaceOf is the space of a real run of the KG: every table is in the schema of the KG.
func SpaceOf(kgNo int64) Space { return Space{KGNo: kgNo} }

// KGSchema is the schema of the KG.
func (sp Space) KGSchema() string { return SchemaName(sp.KGNo) }

// readSchema is the schema the tables that are not work tables are named in.
func (sp Space) readSchema() string {
	if sp.Mirror != "" {
		return sp.Mirror
	}
	return sp.KGSchema()
}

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
	return sp.readSchema()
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

// WorkTableSteps are the statements that make the work tables (and their indexes) of the space in its work schema, as a KG is made with them.
func (sp Space) WorkTableSteps() []Step {
	var steps []Step
	for _, d := range append(receiveTableDefs(), computeTableDefs()...) {
		steps = append(steps, Step{Phase: InTx, What: WhatTable, Name: d.Name, SQL: d.sql(sp.WorkSchema())})
	}
	for _, d := range ingestIndexDefs() {
		if IsWorkTable(d.Table) {
			steps = append(steps, Step{Phase: InTx, What: WhatIndex, Name: d.Name, SQL: d.sql(sp.WorkSchema(), false)})
		}
	}
	return steps
}

// ReceivePartitionSteps make the partitions of a source in the staged tables, which are work tables. The partition of its raw records is not made:
// it is the KG's (SourcePartitionSteps makes both).
func (sp Space) ReceivePartitionSteps(srcNo int64) ([]Step, error) {
	all, err := sp.SourcePartitionSteps(srcNo)
	if err != nil {
		return nil, err
	}
	var steps []Step
	for _, st := range all {
		if IsWorkTable(st.Name) {
			steps = append(steps, st)
		}
	}
	return steps, nil
}

// TypeTableSteps make the tables of the objects of the types (with their name indexes) in the work schema: a trial of a candidate that adds a type reads a
// table of it that the KG does not have yet, and finds it empty.
func (sp Space) TypeTableSteps(typeNos []int) []Step {
	var steps []Step
	for _, no := range typeNos {
		d := typeTableDef(no)
		steps = append(steps, Step{Phase: InTx, What: WhatTable, Name: d.Name, SQL: d.sql(sp.WorkSchema())})
		for _, ix := range typeIndexDefs(no) {
			steps = append(steps, Step{Phase: InTx, What: WhatIndex, Name: ix.Name, SQL: ix.sql(sp.WorkSchema(), false)})
		}
	}
	return steps
}
