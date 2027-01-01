package pgschema

// The tables of the assignment of the ids of the groups of a run (ADR-0266 decision 3): calc_group a group of a round and the id it is given, calc_gkey its keys (the
// id each key makes, whether a decision puts it first, whether its records give no name, and the record Go is asked about), calc_grec its records with what they are
// under, calc_ban the ids a decision of different keeps a group from, calc_cand the candidates by rank, calc_gmem what the records keep and calc_place where the
// objects of the decisions stand. calc_born has the objects of decisions of same that are one with another and never were (ADR-0266 decision 10).
const (
	TableCalcGroup = "calc_group"
	TableCalcGKey  = "calc_gkey"
	TableCalcGRec  = "calc_grec"
	TableCalcBan   = "calc_ban"
	TableCalcCand  = "calc_cand"
	TableCalcGMem  = "calc_gmem"
	TableCalcPlace = "calc_place"
	TableCalcBorn  = "calc_born"
)

const typeRefText = `text COLLATE "C"`

// The representative record of the absorbed side of a merge (ADR-0266 decision 10): the hash that names the record in every KG and the feed that made the object.
// NULL when the absorbed object had no record that says what it was.
const (
	ColRepHash  = "rep_hash"
	ColRepFeed  = "rep_feed"
	typeRepHash = "bytea"
	typeRepFeed = "integer"
)

func rankTableDefs() []tableDef {
	return []tableDef{
		{Name: TableCalcGroup, Cols: []string{
			col(ColRound, typeSmall), col(ColLabel, typeBig), col("ord", typeInt), col("sig", typeHash16), col(ColRef, typeRefText), col(ColObjNo, "bigint"),
			"PRIMARY KEY (" + ColRound + ", " + ColLabel + ")",
		}},
		{Name: TableCalcGKey, Cols: []string{
			col(ColRound, typeSmall), col(ColLabel, typeBig), col(ColTypeNo, typeSmall), col(ColCtxNo, typeBig), col("sig", typeHash16), col("raw", typeHash16),
			col(ColAncSigs, "bytea[]"), col("ord", typeInt), col(ColRef, typeRefText), col("first", "boolean NOT NULL DEFAULT false"),
			col("unnamed", "boolean NOT NULL DEFAULT false"), col("qno", typeBig), col(ColRid, typeBig), col(ColFeedNo, typeInt), col(ColKeyOrd, typeSmall),
			col("ctx", "boolean NOT NULL"),
		}},
		{Name: TableCalcGRec, Cols: []string{
			col(ColRound, typeSmall), col(ColLabel, typeBig), col(ColRid, typeBig), col(ColFeedNo, typeInt), col("cur", typeRefText), col("before", typeRefText),
			col("kept", "boolean NOT NULL"),
		}},
		{Name: TableCalcBan, Cols: []string{
			col(ColRound, typeSmall), col(ColLabel, typeBig), col(ColRef, typeRefText+" NOT NULL"),
			"PRIMARY KEY (" + ColRound + ", " + ColLabel + ", " + ColRef + ")",
		}},
		{Name: TableCalcCand, Cols: []string{
			col(ColRound, typeSmall), col("rank", typeSmall), col(ColLabel, typeBig), col(ColRef, typeRefText+" NOT NULL"), col("from_seq", typeBig),
			"PRIMARY KEY (" + ColRound + ", rank, " + ColLabel + ", " + ColRef + ")",
		}},
		{Name: TableCalcGMem, Cols: []string{
			col(ColRid, typeBig), col(ColFeedNo, typeInt), col(ColRef, typeRefText), col("before", typeRefText),
			"PRIMARY KEY (" + ColRid + ", " + ColFeedNo + ")",
		}},
		{Name: TableCalcPlace, Cols: []string{
			col("kind", typeSmall), col(ColRef, typeRefText+" NOT NULL"), col("other", typeRefText+" NOT NULL"), col("side", typeSmall),
			col(ColTypeNo, typeSmall), col("raw", typeHash16), col(ColAncSigs, "bytea[]"),
		}},
		{Name: TableCalcBorn, Cols: []string{
			col(ColRef, typeRefText+" NOT NULL PRIMARY KEY"), col("into_ref", typeRefText+" NOT NULL"), col(ColTypeNo, typeSmall),
			col("cause", typeCause), col(ColRepHash, typeRepHash), col(ColRepFeed, typeRepFeed), col("absorbed_keys", "jsonb"),
		}},
	}
}

func rankIndexDefs() []indexDef {
	return []indexDef{
		{Name: "calc_group_ref", Table: TableCalcGroup, Expr: ColRef},
		{Name: "calc_gkey_label", Table: TableCalcGKey, Expr: ColRound + ", " + ColLabel},
		{Name: "calc_gkey_ref", Table: TableCalcGKey, Expr: ColRef + ", " + ColRound},
		{Name: "calc_gkey_raw", Table: TableCalcGKey, Expr: ColTypeNo + ", raw", Where: "ctx"},
		{Name: "calc_grec_label", Table: TableCalcGRec, Expr: ColRound + ", " + ColLabel + ", cur"},
		{Name: "calc_cand_ref", Table: TableCalcCand, Expr: ColRef + ", " + ColRound + ", rank"},
		{Name: "calc_place_key", Table: TableCalcPlace, Expr: "kind, " + ColTypeNo + ", raw"},
	}
}
