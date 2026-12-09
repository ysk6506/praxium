package ingestsvc

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-485] [REQ-486] The capabilities of a dataset are worked out from the adapter and the settings of the dataset: it is read whole; after a cursor when it is
// incremental; with POST when it says post_reads. A file dataset has no cursor, and the capabilities no adapter has are named and not given.
func TestDscCapabilitiesAreWorkedOutFromTheAdapterAndTheSettingsOfTheDataset(t *testing.T) {
	inc := ingest.Dataset{ReceiveMode: "incremental", Incremental: &ingest.Incremental{Cursor: "updated_at"}}
	post := ingest.Dataset{PostReads: true}
	cases := []struct {
		adapter string
		ds      ingest.Dataset
		want    []string
	}{
		{ingest.AdapterHTTP, ingest.Dataset{}, []string{"full_read"}},
		{ingest.AdapterHTTP, inc, []string{"full_read", "incremental_read"}},
		{ingest.AdapterPostgres, inc, []string{"full_read", "incremental_read"}},
		{ingest.AdapterFile, inc, []string{"full_read"}},
		{ingest.AdapterHTTP, post, []string{"full_read", "post_read"}},
	}
	for _, c := range cases {
		if got := DatasetCapabilities(c.adapter, c.ds); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %+v: %v, want %v", c.adapter, c.ds, got, c.want)
		}
	}
	for _, name := range []string{CapabilityResumeRead, CapabilityKeyedRead} {
		for _, a := range Adapters() {
			for _, have := range a.Capabilities {
				if have == name {
					t.Errorf("the adapter %s says %s, which no port gives yet", a.ID, name)
				}
			}
		}
	}
	if !strings.HasSuffix(CapabilityKeyedRead, "_read") {
		t.Fatal("a capability to read is named by what it reads")
	}
}
