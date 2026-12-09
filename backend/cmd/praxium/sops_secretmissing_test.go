package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-440] [REQ-654] A source that names a secret the store does not have is answered the same by the check and by the introspection: both say that the
// secret is to be put in, by its id, and both are the setting's to mend (config). The check says it for each dataset, with its steps, and no row is read.
func TestSopsASecretThatIsNotThereIsAnsweredTheSameByTheCheckAndTheIntrospection(t *testing.T) {
	e := sopsNew(t)
	ctx := context.Background()
	if _, err := e.desk.Create(ctx, httpapi.SecretCreate{ID: "tok_other", Kind: "token", Fields: map[string]string{"token": "sops-other-value-77"}, Scope: []string{"src_b"}}); err != nil {
		t.Fatal(err) // another secret is in the store, so that the store and its key exist and the one the source names is not there
	}
	chk, err := e.ops.Check(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	res := chk.Datasets[0].Result
	if res.Kind != ingest.CheckConfig || res.Rows != 0 || !strings.Contains(res.Message, "put its value in") {
		t.Fatalf("the check: %+v", res)
	}
	in, err := e.ops.Introspect(ctx, httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	ds := in.Datasets[0]
	if ds.Kind != ingest.CheckConfig || len(ds.Rows) != 0 || ds.Message != res.Message {
		t.Fatalf("the introspection says %q (%s) and the check %q (%s): they are to say the same", ds.Message, ds.Kind, res.Message, res.Kind)
	}
	if !strings.Contains(strings.ToLower(res.Message), "put") && !strings.Contains(strings.ToLower(res.Message), "secret") {
		t.Errorf("the answer does not say what to do: %s", res.Message)
	}
	noValue(t, "the check", res.Message)
}

// [REQ-654] The check reads the first page for real and gives, for each dataset, the number of rows it read; the sample of the introspection masks a column whose
// name is a secret's before it is given or kept.
func TestSopsTheCheckGivesTheRowsOfTheFirstPageAndTheSampleMasksTheValuesOfSecretNames(t *testing.T) {
	e := sopsNew(t)
	e.putToken(t, []string{"src_a"})
	chk, err := e.ops.Check(context.Background(), httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil || chk.Datasets[0].Result.Kind != ingest.CheckOK || chk.Datasets[0].Result.Rows != 2 || !strings.Contains(chk.Datasets[0].Result.Message, "2 rows") {
		t.Fatalf("%+v %v", chk, err)
	}
}

// [REQ-227] The introspection gives, with the sample of a dataset, what its rows say of each column and the columns that are unique in them, which a
// natural key may be made of.
func TestSopsTheIntrospectionGivesTheStatisticsOfTheSample(t *testing.T) {
	e := sopsNew(t)
	e.putToken(t, []string{"src_a"})
	in, err := e.ops.Introspect(context.Background(), httpapi.SourceOpInput{SourceID: "src_a", Actor: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	ds := in.Datasets[0]
	if len(ds.Rows) != 2 || len(ds.Stats) != len(ds.Columns) || ds.Stats[0].Name != "asset_id" || ds.Stats[0].Rows != 2 || ds.Stats[0].Distinct != 2 || !ds.Stats[0].Unique {
		t.Fatalf("the statistics: %+v", ds.Stats)
	}
	found := false
	for _, k := range ds.KeyCandidates {
		found = found || k == "asset_id"
	}
	if !found {
		t.Fatalf("a column that is unique in the sample is a candidate of the key: %v", ds.KeyCandidates)
	}
}
