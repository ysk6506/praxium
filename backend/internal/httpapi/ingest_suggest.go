package httpapi

import (
	"context"

	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The suggestion of a mapping (ADR-0008, REQ-227): GET /v1/sources/{source_id}/datasets/{dataset_id}/suggestions?object_type=. It reads the
// definitions and the model and no cell of the source, so it holds no value of a source and needs no more than the role that reads the
// sources. The service of the runs gives it; a server started without -source-ingestion answers server.feature_disabled, as the routes of
// the runs do.

// IngestSuggestions is the suggestion a service of the runs gives; *ingestsvc.Service is it. A service of the runs that is not one answers
// the route as a server without the service.
type IngestSuggestions interface {
	Suggest(ctx context.Context, source, dataset, objectType string) (ingestsvc.MappingSuggestion, error)
}

var _ IngestSuggestions = (*ingestsvc.Service)(nil)

// IngestDatasetCandidates is the search of the datasets that may give an attribute; *ingestsvc.Service is it.
type IngestDatasetCandidates interface {
	SuggestDatasets(ctx context.Context, source, objectType, attribute string) (ingestsvc.DatasetCandidates, error)
}

var _ IngestDatasetCandidates = (*ingestsvc.Service)(nil)

// datasetCandidates serves GET /v1/sources/{source_id}/dataset-candidates?object_type=&attribute= (REQ-227): which datasets of the source may give the attribute.
func (c *call) datasetCandidates() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	finder, ok := svc.(IngestDatasetCandidates)
	if !ok {
		c.featureOff(featureIngest)
		return
	}
	var objectType, attribute string
	for key, values := range c.r.URL.Query() {
		switch key {
		case "object_type":
			objectType = values[len(values)-1]
		case "attribute":
			attribute = values[len(values)-1]
		}
	}
	for name, v := range map[string]string{"object_type": objectType, "attribute": attribute} {
		if v == "" {
			c.fail("invalid_input.param_invalid", map[string]any{"param": name})
			return
		}
	}
	source := c.r.PathValue("source_id")
	if !c.newSight().source(source) {
		c.notFound("source", source)
		return
	}
	got, err := finder.SuggestDatasets(c.r.Context(), source, objectType, attribute)
	switch {
	case err == nil:
		c.serveRows(rowsOfValues(got.Datasets), "", map[string]any{"source": got.Source, "object_type": got.ObjectType, "attribute": got.Attribute},
			"object_type", "attribute")
	case kernel.CodeOf(err) == kernel.CodeInvalidValue:
		c.fail("invalid_input.param_invalid", map[string]any{"param": "object_type or attribute"})
	default:
		c.ingestError(err, ingestRef{source: source})
	}
}

// suggestMapping serves GET /v1/sources/{source_id}/datasets/{dataset_id}/suggestions.
func (c *call) suggestMapping() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	suggester, ok := svc.(IngestSuggestions)
	if !ok {
		c.featureOff(featureIngest)
		return
	}
	var objectType string
	for key, values := range c.r.URL.Query() {
		if key != "object_type" {
			c.fail("invalid_input.param_unknown", map[string]any{"param": key})
			return
		}
		objectType = values[len(values)-1]
	}
	if objectType == "" {
		c.fail("invalid_input.param_invalid", map[string]any{"param": "object_type"})
		return
	}
	source, dataset := c.r.PathValue("source_id"), c.r.PathValue("dataset_id")
	if !c.newSight().source(source) {
		c.notFound("source", source)
		return
	}
	got, err := suggester.Suggest(c.r.Context(), source, dataset, objectType)
	switch {
	case err == nil:
		c.ok(got, map[string]any{})
	case kernel.CodeOf(err) == kernel.CodeInvalidValue:
		c.fail("invalid_input.param_invalid", map[string]any{"param": "object_type"})
	case kernel.CodeOf(err) == kernel.CodeNotFound:
		if _, known := svc.Source(c.r.Context(), source); known != nil {
			c.ingestError(known, ingestRef{source: source}) // the source is not there
			return
		}
		c.fail("not_found.resource", map[string]any{"resource": "dataset", "id": dataset})
	default:
		c.ingestError(err, ingestRef{source: source})
	}
}
