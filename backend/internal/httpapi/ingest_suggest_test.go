package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// sgService is a fake service of the runs that also suggests mappings, with the real rules over one source.
type sgService struct {
	*irFake
	src ingest.Source
	reg *model.Registry
}

func (s sgService) Suggest(_ context.Context, source, dataset, objectType string) (ingest.MappingSuggestion, error) {
	if source != s.src.ID {
		return ingest.MappingSuggestion{}, kernel.Errorf(kernel.CodeNotFound, "no source %s", source)
	}
	return ingest.SuggestMapping(s.reg, s.src, dataset, objectType)
}

// [REQ-227]
// The suggestion route answers what the contract says for the columns of a dataset and a type, and refuses what it cannot answer with the
// code of the thing that is wrong: no type asked, a type that does not exist, a dataset or a source that is not there, a param it does not know.
func TestSuggestRouteAnswersTheContractAndRefusesWhatIsWrong(t *testing.T) {
	reg, err := model.LoadStandard()
	if err != nil {
		t.Fatal(err)
	}
	src, err := ingest.ParseSource(strings.NewReader(`{"id":"src_inventory","name":"Inventory","adapter":"file","datasets":[
	 {"id":"ds_servers","parser":"csv","natural_key":["asset_id"],"columns":[{"name":"asset_id"},{"name":"serial","paths":["serial_number"]},{"name":"manufacturer"},{"name":"rack_asset_id"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	fake := irNewFake()
	fake.sources = irSources()
	e := irServer(t, sgService{irFake: fake, src: src, reg: reg}, access.RoleViewer)
	const route = "/v1/sources/{source_id}/datasets/{dataset_id}/suggestions"

	r := e.get("/v1/sources/src_inventory/datasets/ds_servers/suggestions?object_type=PhysicalServer")
	e.irFits("GET", route, r)
	data := irData(t, r)
	if r.status != http.StatusOK || data["object_type"] != "PhysicalServer" || len(data["attributes"].([]any)) == 0 || len(data["identity"].([]any)) == 0 {
		t.Fatalf("a suggestion: %d %s", r.status, r.body)
	}
	for target, want := range map[string]int{
		"/v1/sources/src_inventory/datasets/ds_servers/suggestions":                           http.StatusBadRequest, // no type
		"/v1/sources/src_inventory/datasets/ds_servers/suggestions?object_type=PhysicalServr": http.StatusBadRequest, // a type that is not there
		"/v1/sources/src_inventory/datasets/ds_servers/suggestions?object_type=Rack&limit=3":  http.StatusBadRequest, // a param it does not know
		"/v1/sources/src_inventory/datasets/ds_nope/suggestions?object_type=Rack":             http.StatusNotFound,
		"/v1/sources/src_nope/datasets/ds_servers/suggestions?object_type=Rack":               http.StatusNotFound,
	} {
		if r := e.get(target); r.status != want {
			t.Errorf("%s: %d %s, want %d", target, r.status, r.body, want)
		}
	}
	// a server without the service, or with one that does not suggest, says it has no service
	for name, svc := range map[string]*irEnv{"no service": irServer(t, nil, access.RoleViewer), "a service that does not suggest": irServer(t, fake, access.RoleViewer)} {
		if r := svc.get("/v1/sources/src_inventory/datasets/ds_servers/suggestions?object_type=Rack"); r.status != http.StatusServiceUnavailable {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
}
