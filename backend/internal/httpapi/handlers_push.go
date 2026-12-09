package httpapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
)

// The routes of what comes into a source from outside, and of what is done to what a source gave: the ingestion envelope (REQ-123,
// REQ-224), the targeted refresh (REQ-225) and the masking of raw records (REQ-238). Like the other routes of the runs they judge the role,
// read the request, ask the service and say its answer in the words of the contract.

// PushService is what the route of the envelopes needs of the service of the runs; *ingestsvc.Service is it.
type PushService interface {
	Push(ctx context.Context, kg string, env ingest.Envelope, event string, viaWebhook bool) (ingestsvc.PushResult, error)
}

// RefreshService is what the route of the refreshes needs; *ingestsvc.Service is it.
type RefreshService interface {
	Refresh(ctx context.Context, kg, source string, targets []ingest.RefreshTarget, accept []string) (ingestsvc.RunID, error)
}

// MaskService is what the route of the masks needs; *ingestsvc.Service is it.
type MaskService interface {
	MaskRaw(ctx context.Context, kg, source, dataset string, keys []string) (int64, error)
}

// ingesters are the roles that may push an envelope: the roles of the ability push_data.
var ingesters = []string{string(access.RoleIngester)}

func pushRoutes() []routeSpec {
	return []routeSpec{
		post(envelopePath, ingesters, (*call).pushEnvelope),
		post("/v1/kgs/{kg}/refreshes", operators, (*call).startRefresh),
		post("/v1/kgs/{kg}/raw-record-masks", admins, (*call).maskRawRecords),
	}
}

// envelopePath is the entrance of the envelopes.
const envelopePath = "/v1/ingest/envelopes"

// pushKG is the KG an envelope is received into: the envelope names the source and the dataset and no KG, so it is main.
const pushKG = "main"

// pushEnvelope serves POST /v1/ingest/envelopes: the envelope is read as the pages of its dataset by a run of the source, which goes on in the
// background; the answer says how many records the envelope held, how many the flow does not take, and the run. The same capture sent again
// is received once and says the run it made. The caller needs the right to push to that source.
func (c *call) pushEnvelope() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	ps, ok := svc.(PushService)
	if !ok {
		c.fail("server.ingest_disabled", nil)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(c.r.Body, ingest.MaxEnvelopeBytes+1))
	if err != nil {
		c.fail("invalid_input.envelope_too_large", map[string]any{"max_bytes": ingest.MaxEnvelopeBytes})
		return
	}
	if len(raw) > ingest.MaxEnvelopeBytes {
		c.fail("invalid_input.envelope_too_large", map[string]any{"max_bytes": ingest.MaxEnvelopeBytes})
		return
	}
	env, err := ingest.ParseEnvelope(bytes.NewReader(raw), 0)
	if err != nil {
		c.fail("invalid_input.field", nil, field("/", "invalid_input.field_format", map[string]any{"expected": "an ingestion envelope of version " + ingest.EnvelopeVersion}))
		return
	}
	if !c.s.authz.Decide(c.subject, access.AbilityPushData, access.Target{Kind: "source", ID: env.SourceID}).Allowed {
		c.fail("permission.role_missing", map[string]any{"required": rolesOf(access.AbilityPushData), "ability": string(access.AbilityPushData)})
		return
	}
	res, err := ps.Push(c.r.Context(), pushKG, env, "", false)
	if err != nil {
		c.ingestError(err, ingestRef{kg: pushKG, source: env.SourceID, dataset: env.DatasetID})
		return
	}
	c.audit("envelope_received", "source_id", env.SourceID, "dataset_id", env.DatasetID, "capture_id", env.CaptureID, "records", res.Records, "run_id", res.Run, "duplicate", res.Duplicate)
	if res.Run != 0 {
		c.w.Header().Set("Location", "/v1/sync-runs/"+strconv.FormatInt(res.Run, 10))
	}
	c.accepted(map[string]any{"capture_id": env.CaptureID, "accepted": res.Records - res.Rejected, "rejected": res.Rejected, "redacted_again": 0,
		"run_id": res.Run, "duplicate": res.Duplicate}, map[string]any{})
}

type refreshBody struct {
	Source  string                 `json:"source_id"`
	Targets []ingest.RefreshTarget `json:"targets"`
	Accept  []string               `json:"accept"`
}

// startRefresh serves POST /v1/kgs/{kg}/refreshes: the records it names are read again and applied by a run, which is the answer (202), as
// the answer of a start of a run is.
func (c *call) startRefresh() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	rs, ok := svc.(RefreshService)
	if !ok {
		c.fail("server.ingest_disabled", nil)
		return
	}
	var body refreshBody
	if !c.readIdempotent(&body) {
		return
	}
	switch {
	case body.Source == "":
		c.fail("invalid_input.field_required", map[string]any{}, field("/source_id", "invalid_input.field_required", map[string]any{}))
		return
	case !ingestsvc.ValidID(body.Source):
		c.fail("invalid_input.field", nil, field("/source_id", "invalid_input.field_format", map[string]any{"expected": "an id of a source"}))
		return
	}
	kg := c.r.PathValue("kg")
	no, err := rs.Refresh(c.r.Context(), kg, body.Source, body.Targets, body.Accept)
	if err != nil {
		if kindInvalid(err) {
			c.fail("invalid_input.field", nil, field("/targets", "invalid_input.field_format", map[string]any{"expected": "one to " + strconv.Itoa(ingest.MaxRefreshKeys) + " keys of the datasets of the source"}))
			return
		}
		c.ingestError(err, ingestRef{kg: kg, source: body.Source})
		return
	}
	c.audit("refresh_started", "run_id", no, "kg", kg, "source_id", body.Source, "datasets", len(body.Targets))
	run, err := svc.Get(c.r.Context(), no)
	if err != nil {
		c.ingestError(err, ingestRef{run: strconv.FormatInt(no, 10)})
		return
	}
	c.w.Header().Set("Location", "/v1/sync-runs/"+strconv.FormatInt(no, 10))
	data, meta := c.runAnswer(run)
	c.accepted(data, meta)
}

type maskBody struct {
	Source  string   `json:"source_id"`
	Dataset string   `json:"dataset_id"`
	Keys    []string `json:"keys"`
	Reason  string   `json:"reason"`
}

// maxMaskReason is the longest reason of a mask, as the audit log writes it.
const maxMaskReason = 200

// maskRawRecords serves POST /v1/kgs/{kg}/raw-record-masks: the content of the raw records the keys name is taken out, and what stays of a
// record is its place and its hash. The reason is needed and goes in the audit log with who asked, the source, the dataset and how many.
func (c *call) maskRawRecords() {
	svc, ok := c.ingestService()
	if !ok {
		return
	}
	ms, ok := svc.(MaskService)
	if !ok {
		c.fail("server.ingest_disabled", nil)
		return
	}
	var body maskBody
	if !c.readIdempotent(&body) {
		return
	}
	var errs []fieldError
	if !ingestsvc.ValidID(body.Source) {
		errs = append(errs, field("/source_id", "invalid_input.field_format", map[string]any{"expected": "an id of a source"}))
	}
	if !ingestsvc.ValidID(body.Dataset) {
		errs = append(errs, field("/dataset_id", "invalid_input.field_format", map[string]any{"expected": "an id of a dataset"}))
	}
	if n := len(body.Keys); n == 0 || n > ingest.MaxRefreshKeys {
		errs = append(errs, field("/keys", "invalid_input.field_format", map[string]any{"expected": "from 1 to " + strconv.Itoa(ingest.MaxRefreshKeys) + " keys"}))
	}
	if r := strings.TrimSpace(body.Reason); r == "" || len(r) > maxMaskReason {
		errs = append(errs, field("/reason", "invalid_input.field_format", map[string]any{"expected": "the reason, 1 to " + strconv.Itoa(maxMaskReason) + " bytes"}))
	}
	if len(errs) > 0 {
		c.fail("invalid_input.field", nil, errs...)
		return
	}
	kg := c.r.PathValue("kg")
	n, err := ms.MaskRaw(c.r.Context(), kg, body.Source, body.Dataset, body.Keys)
	if err != nil {
		c.ingestError(err, ingestRef{kg: kg, source: body.Source, dataset: body.Dataset})
		return
	}
	c.audit("raw_records_masked", "kg", kg, "source_id", body.Source, "dataset_id", body.Dataset, "asked", len(body.Keys), "masked", n, "reason", strings.TrimSpace(body.Reason))
	c.w.Header().Set("Cache-Control", "no-store")
	c.writeJSON(http.StatusOK, jsonMediaType, envelope{Data: map[string]any{"source_id": body.Source, "dataset_id": body.Dataset, "asked": len(body.Keys), "masked": n},
		Meta: map[string]any{"trace_id": c.trace}})
}
