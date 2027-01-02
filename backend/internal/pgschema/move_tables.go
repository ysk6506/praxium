package pgschema

// moveTableDefs are the tables of what the records that the run moves from one object to another make of the objects (ADR-0266). calc_move has a row for each pair of
// objects with such a record: native says one of the records was the object's own (not one a merge had brought to it), keyed that a line of the index of the object is
// the other's now, and via 2 that it is so because their parents merged. calc_event has the identity events the apply of the run writes.
func moveTableDefs() []tableDef {
	return []tableDef{
		{Name: TableCalcMove, Cols: []string{
			col(ColObjNo, typeBig), col("to_no", typeBig), col("native", "boolean NOT NULL"), col("keyed", "boolean NOT NULL DEFAULT false"),
			col("via", "smallint NOT NULL DEFAULT 0"), "PRIMARY KEY (" + ColObjNo + ", to_no)",
		}},
		{Name: TableCalcEvent, Cols: []string{
			col("retired_obj_no", "bigint NOT NULL PRIMARY KEY"), col("into_obj_no", typeBig), col("event_kind", "text NOT NULL"),
			col("cause", "text NOT NULL DEFAULT ''"), col("link_map", "jsonb NOT NULL DEFAULT '[]'"), col(ColRepHash, typeRepHash), col(ColRepFeed, typeRepFeed),
			col("absorbed_keys", "jsonb"),
		}},
	}
}
