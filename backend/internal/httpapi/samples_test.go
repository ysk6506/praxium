package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/contract"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// The conformance tests exercise every operation of the contract, and the set
// of operations is derived: it is the route table of the server and the
// contract together, not a list written here. A request for each operation is
// built from data, so a handler that adds a route adds data and no code here:
//
//   - pathSamples gives a value for each path parameter by its name;
//   - requestSamples overrides, per "METHOD /path", the query string, the
//     body or the status the request is expected to answer with;
//   - without an override the body is the example the contract itself gives
//     for the request, and the status is 200.
//
// A route that needs more than the contract gives is added to these two tables. An
// operation whose request cannot be built, or that does not answer as its
// sample says, fails the conformance tests: there is no way to leave a route unexercised.
var pathSamples = map[string]string{
	"type_id": "ot.site", "link_type_id": "lt.located_in", "action_type_id": "ac.acknowledge_alarm",
	"trait_id": "tr.common", "scheme_id": "is.array_system_id", "code": "auth.token_missing",
	"kg": "main", "object_id": sampleRackID,
	"user_id": "ada", "account_id": "ingest-demo", "token_id": "pxm_0123456789abcdef",
	"source_id": "src_inventory", "run_id": "R-000007", "trial_id": "T-000003", "item_id": "item-0123456789abcdef", "branch_id": "B-000001", "proposal_id": "P-000001", "set_no": "2", "dataset_id": "ds_servers", "edge_id": "next-machine", "objective_id": "fresh-servers", "mapping_id": "map_inventory", "rule_id": "servers-failing", "target_id": "ot.site", "catalog_name": "receive-modes", "revision": "1", "store_id": "falkor-main", "secret_id": "inventory_login", "version": "1", "query_id": "servers-in-rack", "grant_id": "g-0123abcd", "switch_id": "saved_servers-in-rack",
	"resource_kind": "source", "resource_id": "src_inventory", "alert_id": "iss_0123456789abcdef", "deletion_id": "KD-000001", "rekey_id": "RK-000001",
	"candidate_id": "dc-0123456789abcdef01234567", "event_id": "ie-7-0", "type_name": "Rack", "from_kg_version_id": "kv_00000000000000000000000000000001", "to_kg_version_id": "kv_00000000000000000000000000000002",
	"webhook_id": "alerts",
}

// sampleSpec overrides what a sample would otherwise be.
type sampleSpec struct {
	// Query is added to the target, after "?".
	Query string
	// Body replaces the contract's example of the request body.
	Body string
	// Status is the answer the request is expected to get; 0 means 200.
	Status int
}

var requestSamples = map[string]sampleSpec{
	// The life of a KG, the uploads, the actions on the runs and the sources, and the batch of overlays (ADR-0254): the samples run as a viewer, who holds the role of none
	// of the routes that change something, and the server of the samples keeps no KG service and no input folder (503). Their answers are in rst_routes_test.go.
	"POST /v1/kgs":                                {Status: http.StatusForbidden},
	"DELETE /v1/kgs/{kg}":                         {Status: http.StatusForbidden},
	"GET /v1/kg-deletions":                        {Status: http.StatusServiceUnavailable},
	"GET /v1/kg-deletions/{deletion_id}":          {Status: http.StatusServiceUnavailable},
	"POST /v1/kg-deletions/{deletion_id}:approve": {Status: http.StatusForbidden},
	"POST /v1/kg-deletions/{deletion_id}:cancel":  {Status: http.StatusForbidden},
	"POST /v1/kg-deletions/{deletion_id}:retry":   {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/rekeys":                    {Status: http.StatusForbidden},
	"GET /v1/kgs/{kg}/rekeys":                     {Status: http.StatusForbidden},
	"GET /v1/kgs/{kg}/rekeys/{rekey_id}":          {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/rekeys/{rekey_id}:cancel":  {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/graph-store:cancel":        {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}/uploads":        {Status: http.StatusForbidden, Body: "{}"},
	"GET /v1/sources/{source_id}/uploads":         {Status: http.StatusServiceUnavailable},
	"POST /v1/sync-runs/{run_id}:rerun":           {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}:pause":          {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}:resume":         {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}:reset-breaker":  {Status: http.StatusForbidden},
	"POST /v1/type-overlays:batch":                {Status: http.StatusForbidden},
	// The grants, the audit record, the switches of the queries and the hold of the sources of a secret (ADR-0194): the samples run as a viewer,
	// who holds none of the roles of these routes. Their answers are in grants_rest_test.go and audit_rest_test.go.
	"GET /v1/grants":                               {Status: http.StatusForbidden},
	"POST /v1/grants":                              {Status: http.StatusForbidden},
	"GET /v1/grants/{grant_id}":                    {Status: http.StatusForbidden},
	"POST /v1/grants/{grant_id}:revoke":            {Status: http.StatusForbidden},
	"GET /v1/audit-records":                        {Status: http.StatusForbidden},
	"GET /v1/usage-records":                        {Status: http.StatusForbidden},
	"GET /v1/unread-items":                         {Status: http.StatusForbidden},
	"GET /v1/kgs/{kg}/flapping-states":             {Status: http.StatusForbidden},
	"GET /v1/query-switches":                       {Status: http.StatusForbidden},
	"POST /v1/query-switches":                      {Status: http.StatusForbidden},
	"POST /v1/query-switches/{switch_id}:restore":  {Status: http.StatusForbidden},
	"POST /v1/secrets/{secret_id}:hold-sources":    {Status: http.StatusForbidden},
	"POST /v1/secrets/{secret_id}:release-sources": {Status: http.StatusForbidden},
	// The health of the data (ADR-0203): the catalog of the metrics is closed and fixed by the build; the rest is read from the observability, which a server
	// put together without one lacks (503). Their answers with one are in observe_rest_test.go.
	// The users, the keys of the webhooks, the entrance of the webhooks, the raw records and the masks (ADR-0256): the samples run as a viewer on a server with no
	// directory, no service of the sources and no entrance; what a viewer may not do answers 403 and a server without a part says so with its own code.
	// Their answers with the parts are in wfb_access_rest_test.go and in cmd/praxium (wfb_e2e_test.go, wfb_hooks_test.go, wfb_receive_test.go).
	"GET /v1/users/{user_id}":                                                          {Status: http.StatusForbidden},
	"PATCH /v1/users/{user_id}":                                                        {Status: http.StatusForbidden},
	"POST /v1/users/{user_id}:enable":                                                  {Status: http.StatusForbidden},
	"POST /v1/system-accounts/{account_id}:rotate-token":                               {Status: http.StatusForbidden},
	"GET /v1/sources/{source_id}/webhook-keys":                                         {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}/webhook-keys":                                        {Status: http.StatusForbidden},
	"GET /v1/sources/{source_id}/webhook-keys/{webhook_id}":                            {Status: http.StatusForbidden},
	"DELETE /v1/sources/{source_id}/webhook-keys/{webhook_id}":                         {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}/webhook-keys/{webhook_id}:rotate":                    {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}/webhook-keys/{webhook_id}/versions/{version}:retire": {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}/webhooks/{webhook_id}:receive":                       {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/raw-records":           {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/sources/{source_id}/datasets/{dataset_id}/field-masks":           {Status: http.StatusServiceUnavailable},
	// The sets of the definitions are read from the service of the items, which a server without -source-ingestion lacks (503) (ADR-0256).
	"GET /v1/definition-sets": {Status: http.StatusServiceUnavailable},
	// The version numbers of the server are for operators and administrators; their answers are in serverinfo_test.go.
	"GET /v1/server-info":                                   {Status: http.StatusForbidden},
	"POST /v1/metrics:query":                                {Status: http.StatusServiceUnavailable},
	"GET /v1/objectives":                                    {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/health":                               {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/health/{resource_kind}/{resource_id}": {Status: http.StatusServiceUnavailable},
	"POST /v1/kgs/{kg}/queries:quality":                     {Status: http.StatusServiceUnavailable},
	// The alerts (ADR-0216): the world of the samples has none, so they answer 503, and the actions are for operators. Their answers with alerts are in alerts_rest_test.go.
	"GET /v1/alert-rules":                    {Status: http.StatusServiceUnavailable},
	"GET /v1/alert-heartbeat":                {Status: http.StatusServiceUnavailable},
	"GET /v1/alerts":                         {Status: http.StatusServiceUnavailable},
	"GET /v1/alerts/{alert_id}":              {Status: http.StatusServiceUnavailable},
	"POST /v1/alerts/{alert_id}:acknowledge": {Status: http.StatusForbidden},
	"POST /v1/alerts/{alert_id}:silence":     {Status: http.StatusForbidden},
	"POST /v1/alerts/{alert_id}:unsilence":   {Status: http.StatusForbidden},
	// The candidates for duplicates (ADR-0242): the world of the samples keeps none (503), and the rescan is for operators. Their answers with candidates are
	// in duplicates_rest_test.go.
	"GET /v1/kgs/{kg}/duplicate-candidates":                {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/duplicate-candidates/{candidate_id}": {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/duplicate-scans":                     {Status: http.StatusServiceUnavailable},
	"POST /v1/kgs/{kg}/duplicate-scans:rescan":             {Status: http.StatusForbidden},
	// The decisions on duplicates (ADR-0242): the identity exceptions are written like the other kinds (ADR-0245), and the identity events are read from the book
	// of the graph, which the world of the samples lacks. Their answers are in duplicates_rest_test.go.
	"GET /v1/identity-exceptions":                                   {Status: http.StatusServiceUnavailable},
	"POST /v1/identity-exceptions":                                  {Status: http.StatusForbidden},
	"POST /v1/identity-exceptions:validate":                         {Status: http.StatusServiceUnavailable},
	"GET /v1/identity-exceptions/{type_name}":                       {Status: http.StatusServiceUnavailable},
	"PUT /v1/identity-exceptions/{type_name}":                       {Status: http.StatusForbidden},
	"DELETE /v1/identity-exceptions/{type_name}":                    {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/duplicate-candidates/{candidate_id}:propose": {Status: http.StatusForbidden},
	"GET /v1/kgs/{kg}/identity-events":                              {Status: http.StatusServiceUnavailable},
	"GET /v1/kgs/{kg}/identity-events/{event_id}":                   {Status: http.StatusServiceUnavailable},
	"POST /v1/kgs/{kg}/identity-events/{event_id}:revert":           {Status: http.StatusForbidden},
	// The difference of two versions (REQ-130): the world of the samples has sealed none, so the versions are not found. Its answers
	// with versions are in kg_versions_test.go.
	"GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}": {Status: http.StatusNotFound},
	"POST /v1/kgs/{kg}/value-checks":                                               {Body: `{"object_id":"` + sampleRackID + `","expected":{"name":"Rack 1"},"since":"2030-01-01T00:00:00Z"}`},
	"POST /v1/kgs/{kg}/objects:search":                                             {Body: `{"object_type":"Rack","limit":2}`},
	// The management of users, service accounts and tokens (ADR-0044). The samples run as a viewer on a server with
	// no directory: the routes for administrators answer 403, and the two that any caller may use answer 503 server.feature_disabled
	// (ADR-0214) as there is nothing to manage. Their answers with a directory are in identity_test.go.
	"GET /v1/users":                                 {Status: http.StatusForbidden},
	"POST /v1/users":                                {Status: http.StatusForbidden},
	"POST /v1/users/{user_id}:disable":              {Status: http.StatusForbidden},
	"GET /v1/system-accounts":                       {Status: http.StatusForbidden},
	"POST /v1/system-accounts":                      {Status: http.StatusForbidden},
	"POST /v1/system-accounts/{account_id}:disable": {Status: http.StatusForbidden},
	"POST /v1/tokens":                               {Status: http.StatusForbidden},
	"GET /v1/tokens":                                {Status: http.StatusServiceUnavailable},
	"GET /v1/tokens/{token_id}":                     {Status: http.StatusServiceUnavailable},
	"POST /v1/tokens/{token_id}:revoke":             {Status: http.StatusServiceUnavailable},
	// The sources and the runs of the sources (ADR-0135). The samples run as a viewer on a server that was not started with
	// -source-ingestion: the reads say so with their own code (a server without a service is not a route that is missing), and
	// the start and the cancel are for operators. Their answers with a service are in ingestrest_test.go.
	"GET /v1/sources":             {Status: http.StatusServiceUnavailable},
	"GET /v1/sources/{source_id}": {Status: http.StatusServiceUnavailable},
	"GET /v1/sources/{source_id}/datasets/{dataset_id}/suggestions": {Query: "object_type=PhysicalServer", Status: http.StatusServiceUnavailable},
	"GET /v1/sources/{source_id}/dataset-candidates":                {Query: "object_type=PhysicalServer&attribute=serial_number", Status: http.StatusServiceUnavailable},
	"GET /v1/sync-runs":                   {Status: http.StatusServiceUnavailable},
	"POST /v1/sync-runs":                  {Status: http.StatusForbidden},
	"GET /v1/sync-runs/{run_id}":          {Status: http.StatusServiceUnavailable},
	"POST /v1/sync-runs/{run_id}:cancel":  {Status: http.StatusForbidden},
	"POST /v1/sync-runs/{run_id}:confirm": {Status: http.StatusForbidden},
	"POST /v1/sync-runs/{run_id}:discard": {Status: http.StatusForbidden},
	// The trial ingests (REQ-1513) are for editors; their answers with a service are in trial_ingest_test.go.
	"POST /v1/trial-ingests":                                           {Status: http.StatusForbidden},
	"GET /v1/trial-ingests":                                            {Status: http.StatusForbidden},
	"GET /v1/trial-ingests/{trial_id}":                                 {Status: http.StatusForbidden},
	"POST /v1/trial-ingests/{trial_id}:cancel":                         {Status: http.StatusForbidden},
	"POST /v1/ingest/envelopes":                                        {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}/datasets/{dataset_id}/change-events": {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/refreshes":                                      {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/raw-record-masks":                               {Status: http.StatusForbidden},
	"GET /v1/resources/{resource_kind}/{resource_id}/timeline":         {Status: http.StatusServiceUnavailable},
	// The definition items (REQ-496): the reads, the check and the preview are of the service that holds the definition store, which a
	// server without -source-ingestion lacks (503); the apply is for editors. Their answers with a service are in defitems_test.go.
	"GET /v1/definition-items":           {Status: http.StatusServiceUnavailable},
	"GET /v1/definition-items/{item_id}": {Status: http.StatusServiceUnavailable},
	"POST /v1/definition-items:validate": {Status: http.StatusServiceUnavailable},
	"POST /v1/definition-items:preview":  {Status: http.StatusServiceUnavailable},
	"POST /v1/definition-items:apply":    {Status: http.StatusForbidden},
	// The check and the introspection of a source are for the roles that inspect sources, and the secrets: the reads are of the service that
	// holds the secret store, which a server without -source-ingestion lacks (503), the changes are for operators and admins. Their answers
	// with a service are in sourceops_test.go and secrets_test.go.
	"POST /v1/sources/{source_id}:check":                     {Status: http.StatusForbidden},
	"POST /v1/sources/{source_id}:introspect":                {Status: http.StatusForbidden},
	"POST /v1/sources:check":                                 {Status: http.StatusForbidden},
	"POST /v1/sources:introspect":                            {Status: http.StatusForbidden},
	"GET /v1/secrets":                                        {Status: http.StatusServiceUnavailable},
	"POST /v1/secrets":                                       {Status: http.StatusForbidden},
	"GET /v1/secrets/{secret_id}":                            {Status: http.StatusServiceUnavailable},
	"PATCH /v1/secrets/{secret_id}":                          {Status: http.StatusForbidden},
	"DELETE /v1/secrets/{secret_id}":                         {Status: http.StatusForbidden},
	"POST /v1/secrets/{secret_id}/versions":                  {Status: http.StatusForbidden},
	"POST /v1/secrets/{secret_id}/versions/{version}:retire": {Status: http.StatusForbidden},
	// the lineage of the definitions is read from the service of the items too (lineage_test.go has the answers)
	"GET /v1/definitions-lineage":               {Status: http.StatusServiceUnavailable},
	"GET /v1/definitions-lineage/trace":         {Query: "source_ref=src_inventory/ds_servers/a-1&object_type=Rack&attribute=name", Status: http.StatusServiceUnavailable},
	"POST /v1/definitions-lineage/what-depends": {Status: http.StatusServiceUnavailable},
	// The record problems of a source of a KG (ADR-0154): a read of the service of the runs, so the same code without one. Their answers
	// with a service are in cfv_problems_test.go.
	"GET /v1/kgs/{kg}/sources/{source_id}/record-problems": {Status: http.StatusServiceUnavailable},
	// The acceptance that takes a KG back to the definitions of the server (ADR-0164) is for operators. Its answers are in dgr_accept_test.go.
	"POST /v1/kgs/{kg}/definitions:accept": {Status: http.StatusForbidden},
	// The reload of the definitions a server holds (ADR-0162) is for operators. Its answers with a following are in rld_definitions_test.go.
	"POST /v1/definitions:reload": {Status: http.StatusForbidden},
	// The routes that change the definitions (ADR-0175) run as a viewer on a server with no service of them: the reads say so, the writes are for editors,
	// approvers and admins. Their answers with a service are in dfc_changes_test.go.
	"GET /v1/branches":                                  {Status: http.StatusServiceUnavailable},
	"POST /v1/branches":                                 {Status: http.StatusForbidden},
	"GET /v1/branches/{branch_id}":                      {Status: http.StatusServiceUnavailable},
	"POST /v1/branches/{branch_id}/items:batch":         {Status: http.StatusForbidden},
	"GET /v1/branches/{branch_id}/conflicts":            {Status: http.StatusServiceUnavailable},
	"GET /v1/proposals":                                 {Status: http.StatusServiceUnavailable},
	"GET /v1/proposals/{proposal_id}":                   {Status: http.StatusServiceUnavailable},
	"POST /v1/proposals/{proposal_id}:request-review":   {Status: http.StatusForbidden},
	"POST /v1/proposals/{proposal_id}:approve":          {Status: http.StatusForbidden},
	"POST /v1/proposals/{proposal_id}:close":            {Status: http.StatusForbidden},
	"POST /v1/proposals/{proposal_id}:reject":           {Status: http.StatusForbidden},
	"GET /v1/proposals/{proposal_id}/entries":           {Status: http.StatusServiceUnavailable},
	"POST /v1/proposals/{proposal_id}:merge":            {Status: http.StatusForbidden},
	"POST /v1/proposals/{proposal_id}:record-rationale": {Status: http.StatusForbidden},
	"POST /v1/proposals/{proposal_id}:dry-run":          {Status: http.StatusForbidden},
	"GET /v1/merge-queue":                               {Status: http.StatusServiceUnavailable},
	"GET /v1/merge-policies":                            {Status: http.StatusServiceUnavailable},
	"POST /v1/definition-sets/{set_no}/restores":        {Status: http.StatusForbidden},
	// The graph stores and the graph store of each KG (ADR-0173) are for administrators and operators. Their answers with a service are in
	// graphstore_test.go.
	// The stream of events cannot be sampled with a body that ends; its sample is a request the server refuses. Its answers are in events_test.go.
	"GET /v1/events/stream":                 {Query: "kinds=no_such_kind", Status: http.StatusBadRequest},
	"GET /v1/graph-stores":                  {Status: http.StatusForbidden},
	"POST /v1/graph-stores":                 {Status: http.StatusForbidden},
	"GET /v1/graph-stores/{store_id}":       {Status: http.StatusForbidden},
	"PATCH /v1/graph-stores/{store_id}":     {Status: http.StatusForbidden},
	"DELETE /v1/graph-stores/{store_id}":    {Status: http.StatusForbidden},
	"POST /v1/graph-stores/{store_id}:test": {Status: http.StatusForbidden},
	"PATCH /v1/kgs/{kg}":                    {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/graph-store:rebuild": {Status: http.StatusForbidden},
	// The Cypher query on the copy of a KG (ADR-0207) is of the desk over the graph stores, which a server with none lacks (503). Its answers with a desk are in
	// graphquery_test.go.
	"POST /v1/kgs/{kg}/graph-store:query": {Body: `{"query":"MATCH (n) RETURN n LIMIT 1"}`, Status: http.StatusServiceUnavailable},
	// The queries that people write (ADR-0186): the reads and the calls are of the service over the executor, which a server not started with
	// -queries lacks (503); saving is for editors, the free-form query for editors, operators and admins, the check of all for operators and admins.
	// Their answers with a service are in queries_rest_test.go.
	"GET /v1/saved-queries":               {Status: http.StatusServiceUnavailable},
	"POST /v1/saved-queries":              {Status: http.StatusForbidden},
	"POST /v1/saved-queries:validate":     {Status: http.StatusForbidden},
	"POST /v1/saved-queries:recheck":      {Status: http.StatusForbidden},
	"GET /v1/saved-queries/{query_id}":    {Status: http.StatusServiceUnavailable},
	"PUT /v1/saved-queries/{query_id}":    {Status: http.StatusForbidden},
	"DELETE /v1/saved-queries/{query_id}": {Status: http.StatusForbidden},
	"GET /v1/edge-definitions":            {Status: http.StatusServiceUnavailable},
	// the definitions of the other kinds (ADR-0222): the sample server has no kinds and no store of the definitions
	"POST /v1/objectives":                   {Status: http.StatusForbidden},
	"POST /v1/objectives:validate":          {Status: http.StatusServiceUnavailable},
	"PUT /v1/objectives/{objective_id}":     {Status: http.StatusForbidden},
	"DELETE /v1/objectives/{objective_id}":  {Status: http.StatusForbidden},
	"POST /v1/alert-rules":                  {Status: http.StatusForbidden},
	"POST /v1/alert-rules:validate":         {Status: http.StatusServiceUnavailable},
	"PUT /v1/alert-rules/{rule_id}":         {Status: http.StatusForbidden},
	"DELETE /v1/alert-rules/{rule_id}":      {Status: http.StatusForbidden},
	"POST /v1/edge-definitions":             {Status: http.StatusForbidden},
	"POST /v1/edge-definitions:validate":    {Status: http.StatusServiceUnavailable},
	"PUT /v1/edge-definitions/{edge_id}":    {Status: http.StatusForbidden},
	"DELETE /v1/edge-definitions/{edge_id}": {Status: http.StatusForbidden},
	"POST /v1/type-overlays":                {Status: http.StatusForbidden},
	"POST /v1/type-overlays:validate":       {Status: http.StatusServiceUnavailable},
	"PUT /v1/type-overlays/{target_id}":     {Status: http.StatusForbidden},
	"DELETE /v1/type-overlays/{target_id}":  {Status: http.StatusForbidden},
	"GET /v1/objectives/{objective_id}":     {Status: http.StatusServiceUnavailable},
	// the sources and the mappings are written like the other kinds (ADR-0245): the sample server holds neither the definitions nor the sources
	"POST /v1/source-definitions":                             {Status: http.StatusForbidden},
	"POST /v1/source-definitions:validate":                    {Status: http.StatusServiceUnavailable},
	"PUT /v1/source-definitions/{source_id}":                  {Status: http.StatusForbidden},
	"DELETE /v1/source-definitions/{source_id}":               {Status: http.StatusForbidden},
	"GET /v1/source-definitions":                              {Status: http.StatusServiceUnavailable},
	"GET /v1/source-definitions/{source_id}":                  {Status: http.StatusServiceUnavailable},
	"POST /v1/mapping-definitions":                            {Status: http.StatusForbidden},
	"POST /v1/mapping-definitions:validate":                   {Status: http.StatusServiceUnavailable},
	"PUT /v1/mapping-definitions/{mapping_id}":                {Status: http.StatusForbidden},
	"DELETE /v1/mapping-definitions/{mapping_id}":             {Status: http.StatusForbidden},
	"GET /v1/mapping-definitions":                             {Status: http.StatusServiceUnavailable},
	"GET /v1/mapping-definitions/{mapping_id}":                {Status: http.StatusServiceUnavailable},
	"POST /v1/proposals":                                      {Status: http.StatusForbidden},
	"POST /v1/proposals:validate":                             {Status: http.StatusServiceUnavailable},
	"GET /v1/alert-rules/{rule_id}":                           {Status: http.StatusServiceUnavailable},
	"GET /v1/type-overlays":                                   {Status: http.StatusServiceUnavailable},
	"GET /v1/type-overlays/{target_id}":                       {Status: http.StatusServiceUnavailable},
	"GET /v1/catalog/{catalog_name}":                          {Status: http.StatusNotFound},
	"GET /v1/definition-items/{item_id}/revisions":            {Status: http.StatusServiceUnavailable},
	"GET /v1/definition-items/{item_id}/revisions/{revision}": {Status: http.StatusServiceUnavailable},
	"GET /v1/definition-items/{item_id}/diff":                 {Status: http.StatusServiceUnavailable, Query: "from=1"},
	"GET /v1/edge-definitions/{edge_id}":                      {Status: http.StatusServiceUnavailable},
	"POST /v1/kgs/{kg}/queries:run":                           {Status: http.StatusForbidden},
	"POST /v1/kgs/{kg}/queries:explain":                       {Status: http.StatusForbidden},
	// The same two on the path of a KG (REQ-231), and the read of the reachable set, which only the reader over the query schema makes (ADR-0198).
	"POST /v1/kgs/{kg}/saved-queries/{query_id}:run":     {Status: http.StatusServiceUnavailable},
	"POST /v1/kgs/{kg}/saved-queries/{query_id}:explain": {Status: http.StatusServiceUnavailable},
	"POST /v1/kgs/{kg}/queries:reach":                    {Body: `{"object_id":"` + sampleRackID + `","link_types":["MOUNTED_IN"]}`, Status: http.StatusServiceUnavailable},
}

// sample is one request for an operation.
type sample struct {
	method, target, body string
	status               int
}

var pathParam = regexp.MustCompile(`\{([a-z_]+)\}`)

// derivedOperations is the set of operations the tests exercise: the contract's,
// checked against the server's route table in both directions.
func derivedOperations(t *testing.T) []contract.Operation {
	t.Helper()
	doc, err := contract.ParseDocument(contract.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	ops := doc.Operations()
	known := map[string]bool{}
	for _, op := range ops {
		known[op.Method+" "+op.Path] = true
	}
	for _, r := range httpapi.Routes() {
		if !known[r.Method+" "+r.Path] {
			t.Errorf("the server has %s %s and the contract does not", r.Method, r.Path)
		}
		delete(known, r.Method+" "+r.Path)
	}
	for key := range known {
		t.Errorf("the contract has %s and the server does not", key)
	}
	return ops
}

// sampleOf builds the request for an operation, or says what is missing.
func sampleOf(op contract.Operation) (sample, error) {
	key := op.Method + " " + op.Path
	spec := requestSamples[key]
	var missing []string
	target := pathParam.ReplaceAllStringFunc(op.Path, func(token string) string {
		name := strings.Trim(token, "{}")
		value, ok := pathSamples[name]
		if !ok {
			missing = append(missing, name)
		}
		return value
	})
	if len(missing) > 0 {
		return sample{}, fmt.Errorf("%s: no sample value for the path parameter %s; add it to pathSamples in the test file of the handler", key, strings.Join(missing, ", "))
	}
	if spec.Query != "" {
		target += "?" + spec.Query
	}
	smp := sample{method: op.Method, target: target, body: spec.Body, status: spec.Status}
	if smp.status == 0 {
		smp.status = http.StatusOK
	}
	if hasRequestBody(op) && smp.body == "" {
		example, ok := requestExample(op)
		if !ok {
			return sample{}, fmt.Errorf("%s takes a body and has neither an example in the contract nor an entry in requestSamples", key)
		}
		smp.body = example
	}
	return smp, nil
}

func contractTree() map[string]any {
	var root map[string]any
	if err := json.Unmarshal(contract.OpenAPI(), &root); err != nil {
		panic(err)
	}
	return root
}

func operationNode(op contract.Operation) map[string]any {
	paths, _ := contractTree()["paths"].(map[string]any)
	item, _ := paths[op.Path].(map[string]any)
	node, _ := item[strings.ToLower(op.Method)].(map[string]any)
	return node
}

func hasRequestBody(op contract.Operation) bool {
	_, ok := operationNode(op)["requestBody"]
	return ok
}

// requestExample is the example the contract gives for the JSON body of an operation.
func requestExample(op contract.Operation) (string, bool) {
	body, _ := operationNode(op)["requestBody"].(map[string]any)
	content, _ := body["content"].(map[string]any)
	media, _ := content["application/json"].(map[string]any)
	example, ok := media["example"]
	if !ok {
		return "", false
	}
	raw, err := json.Marshal(example)
	return string(raw), err == nil
}

// sampleKeys numbers the Idempotency-Keys the samples of the tests send.
var sampleKeys atomic.Int64

// send sends a sample; withToken adds the fake token.
func (h *harness) send(smp sample, withToken bool, headers ...string) reply {
	h.t.Helper()
	req := httptest.NewRequest(smp.method, smp.target, strings.NewReader(smp.body))
	if smp.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if withToken {
		req.Header.Set("Authorization", "Bearer "+testToken)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	// A POST has an Idempotency-Key (ADR-0241): a call of a test that does not name one gets a new one; a test that wants no key names it with an empty value.
	if smp.method == http.MethodPost && len(req.Header.Values("Idempotency-Key")) == 0 {
		req.Header.Set("Idempotency-Key", fmt.Sprintf("sample-key-%08d", sampleKeys.Add(1)))
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	flat := map[string]string{}
	for k, v := range rec.Header() {
		flat[strings.ToLower(k)] = v[0]
	}
	return reply{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes(), headers: flat}
}

// newSampleHarness is the server the samples run against: the standard model
// and a store that holds a small world, so that the KG routes give real answers.
func newSampleHarness(t *testing.T, roles ...access.Role) *harness {
	t.Helper()
	return buildKGWorld(t, kgOptions{calls: httpapi.Limits{Burst: 1000}}, roles...).harness
}
