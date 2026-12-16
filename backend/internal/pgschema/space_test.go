package pgschema_test

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/pgschema"
)

func TestSpcTheWorkTablesAreInTheWorkSchemaAndTheRestInTheKG(t *testing.T) {
	real := pgschema.SpaceOf(7)
	trial := pgschema.Space{KGNo: 7, Work: "trial_3"}
	for _, c := range []struct{ table, real, trial string }{
		{pgschema.TableObject, `"s_7"."object"`, `"s_7"."object"`},
		{pgschema.TypeTable(4), `"s_7"."t_4"`, `"s_7"."t_4"`},
		{pgschema.TableRecordRef, `"s_7"."record_ref"`, `"s_7"."record_ref"`},
		{pgschema.SourcePartition(pgschema.TableRawRecord, 5), `"s_7"."raw_record_p5"`, `"s_7"."raw_record_p5"`},
		{pgschema.TableCalcRecord, `"s_7"."calc_record"`, `"trial_3"."calc_record"`},
		{pgschema.TableIngestDiff, `"s_7"."ingest_diff"`, `"trial_3"."ingest_diff"`},
		{pgschema.TableStageObject, `"s_7"."stage_object"`, `"trial_3"."stage_object"`},
		{pgschema.SourcePartition(pgschema.TableStageKey, 5), `"s_7"."stage_key_p5"`, `"trial_3"."stage_key_p5"`},
	} {
		if got := real.Ref(c.table); got != c.real {
			t.Errorf("%s in a real run: %s, want %s", c.table, got, c.real)
		}
		if got := trial.Ref(c.table); got != c.trial {
			t.Errorf("%s in a trial: %s, want %s", c.table, got, c.trial)
		}
		if real.Ref(c.table) != pgschema.TableRef(7, c.table) {
			t.Errorf("%s: TableRef is not the real space's", c.table)
		}
	}
}

func TestSpcTheStatementsOfATrialEmptyAndMakeTheTablesOfItsWorkSchemaOnly(t *testing.T) {
	trial := pgschema.Space{KGNo: 7, Work: "trial_3"}
	trunc, err := trial.TruncateComputeSQL()
	if err != nil || strings.Contains(trunc, `"s_7"`) || !strings.Contains(trunc, `"trial_3"."calc_record"`) {
		t.Errorf("the compute tables are emptied in the work schema only: %v %s", err, trunc)
	}
	recv, err := trial.TruncateReceiveSQL(5)
	if err != nil || strings.Contains(recv, `"s_7"`) {
		t.Errorf("the staged tables are emptied in the work schema only: %v %s", err, recv)
	}
	steps, err := trial.SourcePartitionSteps(5)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range steps {
		raw := strings.Contains(st.Name, "raw_record")
		if raw != strings.Contains(st.SQL, `"s_7"`) || strings.Contains(st.SQL, `"s_7"`) && strings.Contains(st.SQL, `"trial_3"`) {
			t.Errorf("the raw records of a source stay with the KG and the staged rows go to the work schema: %s", st.SQL)
		}
	}
	if q := trial.ChunkDigestSQL(); !strings.Contains(q, `"trial_3"."ingest_diff"`) {
		t.Errorf("the digest of a chunk reads the difference of the work schema: %s", q)
	}
}
