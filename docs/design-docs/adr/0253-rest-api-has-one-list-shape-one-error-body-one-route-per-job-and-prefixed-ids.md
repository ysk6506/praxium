---
title: ADR-0253 REST API는 목록 모양 하나, 오류 본문 하나, 일마다 경로 하나, 접두사가 붙은 번호를 쓴다
kind: decision
status: active
enforced_by:
  - backend/internal/httpapi/rcs_contract_test.go
  - backend/internal/httpapi/rcs_routes_test.go
  - backend/internal/httpapi/rcs_errors_test.go
  - backend/internal/httpapi/conflict_fields_test.go
  - backend/internal/httpapi/rcs_ids_test.go
  - backend/internal/httpapi/rcs_kgref_test.go
  - backend/cmd/praxium/removedroutedoc_test.go
  - backend/cmd/praxium/savedquerynewfolder_test.go
  - backend/internal/httpapi/rcs_queryrun_test.go
  - backend/internal/cli/rcs_cli_test.go
  - backend/internal/mcpapi/rcs_mcp_test.go
  - apps/web/src/rcs-screen.test.tsx
breaks_contract:
  - GET /v1/definitions-lineage/trace#200 /data/kg/kg_id
  - GET /v1/kgs#200 /data[]/kg_id
  - GET /v1/kgs/{kg}#200 /data/kg_id
  - GET /v1/kgs/{kg}/flapping-states#200 /data
  - GET /v1/kgs/{kg}/flapping-states#200 /data/flapping_states
  - GET /v1/kgs/{kg}/flapping-states#200 /data/from_change_seq
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]/attribute
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]/example_object_ids
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]/example_object_ids[]
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]/flips
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]/object_type
  - GET /v1/kgs/{kg}/flapping-states#200 /data/groups[]/objects
  - GET /v1/kgs/{kg}/flapping-states#200 /data/lines_read
  - GET /v1/kgs/{kg}/flapping-states#200 /data/to_change_seq
  - GET /v1/kgs/{kg}/flapping-states#200 /data/truncated
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/links
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/links/added
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/links/changed
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/links/retired
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/objects
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/objects/added
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/objects/changed
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/counts/objects/retired
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/from
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/from/change_seq
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/from/kg_version_id
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/after
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/after_basis
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/after_grade
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/before
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/before_basis
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/before_grade
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/change
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/grade_changed
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/masked
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/attributes[]/name
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/change
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/display_name
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/dst_id
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/entity
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/fields
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/fields[]
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/fields[]/after
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/fields[]/before
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/fields[]/name
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/id
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/src_id
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/items[]/type
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/to
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/to/change_seq
  - GET /v1/kgs/{kg}/graph-versions/{from_kg_version_id}/diff/{to_kg_version_id}#200 /data/to/kg_version_id
  - GET /v1/kgs/{kg}/objects
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups[]
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups[]/count
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups[]/direction
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups[]/link_type
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups[]/meaning
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/groups[]/peer_type
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/basis
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/direction
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/grade
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/link_id
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/link_type
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/meaning
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/peer_display_name
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/peer_object_id
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/peer_type
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/step
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/via_hidden
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/items[]/via_object_id
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/object
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/object/display_name
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/object/object_id
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/object/object_type
  - GET /v1/kgs/{kg}/objects/{object_id}/links#200 /data/resolved_from
  - GET /v1/merge-queue#200 /data
  - GET /v1/merge-queue#200 /data/queue
  - GET /v1/merge-queue#200 /data/queue[]
  - GET /v1/merge-queue#200 /data/queue[]/approved_at
  - GET /v1/merge-queue#200 /data/queue[]/items
  - GET /v1/merge-queue#200 /data/queue[]/items[]
  - GET /v1/merge-queue#200 /data/queue[]/position
  - GET /v1/merge-queue#200 /data/queue[]/proposal_id
  - GET /v1/merge-queue#200 /data/queue[]/ready
  - GET /v1/merge-queue#200 /data/queue[]/stale
  - GET /v1/merge-queue#200 /data/queue[]/title
  - GET /v1/merge-queue#200 /data/queue[]/waits_for
  - GET /v1/merge-queue#200 /data/queue[]/waits_for[]
  - GET /v1/sources#200 /data[]/last_run/id
  - GET /v1/sources/{source_id}#200 /data/last_run/id
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/attribute
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]/column
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]/dataset
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]/has_identity
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]/reasons
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]/reasons[]
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/datasets[]/score
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/object_type
  - GET /v1/sources/{source_id}/dataset-candidates#200 /data/source
  - GET /v1/sync-runs#200 /data[]/id
  - GET /v1/sync-runs/{run_id} param path:run_id
  - GET /v1/sync-runs/{run_id}#200 /data/id
  - GET /v1/trial-ingests#200 /data[]/id
  - GET /v1/trial-ingests/{trial_id} param path:trial_id
  - GET /v1/trial-ingests/{trial_id}#200 /data/id
  - PATCH /v1/kgs/{kg}#200 /data/kg_id
  - POST /v1/ingest/envelopes#202 /data/run_id
  - POST /v1/kgs/{kg}/graph-store:query#200 /data
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/columns
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/columns[]
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/elapsed_ms
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/rows
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/rows[]
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/rows[][]
  - POST /v1/kgs/{kg}/graph-store:query#200 /data/truncated
  - POST /v1/kgs/{kg}/graph-store:query#200 /meta/result_complete/next_cursor
  - POST /v1/kgs/{kg}/graph-store:query#200 /meta/result_complete/reason
  - POST /v1/kgs/{kg}/graph-store:rebuild#202 /data/kg_id
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/basis
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/deprecated
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/freshness
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/freshness/age_seconds
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/freshness/expected_seconds
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/freshness/observed_at
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/freshness/state
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/grade
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/masked
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/name
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/reason
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/seen_at
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/source_ref
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/stale
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/unit
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/value
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/attributes[]/volatile
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/counts
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/counts/assumed
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/counts/fact
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/counts/unknown
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/min_grade
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/worst_freshness
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/worst_freshness/attribute
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/worst_freshness/oldest_age_seconds
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/evidence/worst_freshness/source_ref
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/identifiers
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/identifiers[]
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/identifiers[]/scheme
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/identifiers[]/scope
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/identifiers[]/value
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/groups
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/groups[]
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/groups[]/count
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/groups[]/direction
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/groups[]/link_type
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/in
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/link_counts/out
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/object
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/object/display_name
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/object/object_id
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/object/object_type
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/provenance_refs
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/provenance_refs[]
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/resolved_from
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/valid
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/valid/from_change_seq
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/items[]/valid/to_change_seq
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/not_found
  - POST /v1/kgs/{kg}/objects:batch-get#200 /data/not_found[]
  - POST /v1/kgs/{kg}/queries:find
  - POST /v1/kgs/{kg}/queries:get
  - POST /v1/kgs/{kg}/queries:health
  - POST /v1/kgs/{kg}/queries:neighbors
  - POST /v1/kgs/{kg}/queries:reach#200 /data
  - POST /v1/kgs/{kg}/queries:reach#200 /data/items
  - POST /v1/kgs/{kg}/queries:reach#200 /data/items[]
  - POST /v1/kgs/{kg}/queries:reach#200 /data/items[]/depth
  - POST /v1/kgs/{kg}/queries:reach#200 /data/items[]/display_name
  - POST /v1/kgs/{kg}/queries:reach#200 /data/items[]/object_id
  - POST /v1/kgs/{kg}/queries:reach#200 /data/items[]/object_type
  - POST /v1/kgs/{kg}/queries:reach#200 /data/object
  - POST /v1/kgs/{kg}/queries:reach#200 /data/object/display_name
  - POST /v1/kgs/{kg}/queries:reach#200 /data/object/object_id
  - POST /v1/kgs/{kg}/queries:reach#200 /data/object/object_type
  - POST /v1/kgs/{kg}/queries:reach#200 /data/resolved_from
  - POST /v1/kgs/{kg}/queries:run#200 /data
  - POST /v1/kgs/{kg}/queries:run#200 /data/columns
  - POST /v1/kgs/{kg}/queries:run#200 /data/columns[]
  - POST /v1/kgs/{kg}/queries:run#200 /data/columns[]/name
  - POST /v1/kgs/{kg}/queries:run#200 /data/columns[]/type
  - POST /v1/kgs/{kg}/queries:run#200 /data/elapsed_ms
  - POST /v1/kgs/{kg}/queries:run#200 /data/hint
  - POST /v1/kgs/{kg}/queries:run#200 /data/rows
  - POST /v1/kgs/{kg}/queries:run#200 /data/rows[]
  - POST /v1/kgs/{kg}/queries:run#200 /data/rows[][]
  - POST /v1/kgs/{kg}/queries:run#200 /data/truncated
  - POST /v1/kgs/{kg}/queries:run#200 /meta/as_of/watermark
  - POST /v1/kgs/{kg}/queries:run#200 /meta/result_complete/next_cursor
  - POST /v1/kgs/{kg}/refreshes#202 /data/id
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:explain body application/json /kg
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run body application/json /kg
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/columns
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/columns[]
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/columns[]/name
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/columns[]/type
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/elapsed_ms
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/hint
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/rows
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/rows[]
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/rows[][]
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /data/truncated
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /meta/as_of/watermark
  - POST /v1/kgs/{kg}/saved-queries/{query_id}:run#200 /meta/result_complete/next_cursor
  - POST /v1/metrics:query#200 /data[]/run_id
  - POST /v1/saved-queries/{query_id}:explain
  - POST /v1/saved-queries/{query_id}:run
  - POST /v1/sync-runs#202 /data/id
  - POST /v1/sync-runs/{run_id}:cancel param path:run_id
  - POST /v1/sync-runs/{run_id}:cancel#202 /data/id
  - POST /v1/sync-runs/{run_id}:confirm param path:run_id
  - POST /v1/sync-runs/{run_id}:confirm#202 /data/id
  - POST /v1/sync-runs/{run_id}:discard param path:run_id
  - POST /v1/sync-runs/{run_id}:discard#202 /data/id
  - POST /v1/trial-ingests#202 /data/id
  - POST /v1/trial-ingests/{trial_id}:cancel param path:trial_id
  - POST /v1/trial-ingests/{trial_id}:cancel#202 /data/id
  - GET /v1/branches/{branch_id}/conflicts#200 /data
  - GET /v1/branches/{branch_id}/conflicts#200 /data/base_set_no
  - GET /v1/branches/{branch_id}/conflicts#200 /data/clear
  - GET /v1/branches/{branch_id}/conflicts#200 /data/conflicts[]
  - GET /v1/branches/{branch_id}/conflicts#200 /data/conflicts[]/class
  - GET /v1/branches/{branch_id}/conflicts#200 /data/conflicts[]/code
  - GET /v1/branches/{branch_id}/conflicts#200 /data/conflicts[]/item_id
  - GET /v1/branches/{branch_id}/conflicts#200 /data/conflicts[]/message
  - GET /v1/branches/{branch_id}/conflicts#200 /data/conflicts
  - GET /v1/branches/{branch_id}/conflicts#200 /data/head_set_no
  - GET /v1/unread-items#200 /data
  - GET /v1/unread-items#200 /data/attributes[]
  - GET /v1/unread-items#200 /data/attributes[]/attribute
  - GET /v1/unread-items#200 /data/attributes[]/object_type
  - GET /v1/unread-items#200 /data/attributes
  - GET /v1/unread-items#200 /data/feeds[]
  - GET /v1/unread-items#200 /data/feeds[]/attributes[]
  - GET /v1/unread-items#200 /data/feeds[]/attributes
  - GET /v1/unread-items#200 /data/feeds[]/id
  - GET /v1/unread-items#200 /data/feeds[]/item_id
  - GET /v1/unread-items#200 /data/feeds[]/object_type
  - GET /v1/unread-items#200 /data/feeds
  - GET /v1/unread-items#200 /data/object_types[]
  - GET /v1/unread-items#200 /data/object_types
  - GET /v1/unread-items#200 /data/undetermined
  - GET /v1/unread-items#200 /data/undetermined/attributes[]
  - GET /v1/unread-items#200 /data/undetermined/attributes[]/attribute
  - GET /v1/unread-items#200 /data/undetermined/attributes[]/object_type
  - GET /v1/unread-items#200 /data/undetermined/attributes
  - GET /v1/unread-items#200 /data/undetermined/feeds[]
  - GET /v1/unread-items#200 /data/undetermined/feeds[]/attributes[]
  - GET /v1/unread-items#200 /data/undetermined/feeds[]/attributes
  - GET /v1/unread-items#200 /data/undetermined/feeds[]/id
  - GET /v1/unread-items#200 /data/undetermined/feeds[]/item_id
  - GET /v1/unread-items#200 /data/undetermined/feeds[]/object_type
  - GET /v1/unread-items#200 /data/undetermined/feeds
  - GET /v1/unread-items#200 /data/undetermined/object_types[]
  - GET /v1/unread-items#200 /data/undetermined/object_types
  - GET /v1/unread-items#200 /meta/ad_hoc_statements
  - GET /v1/unread-items#200 /meta/lines_read
  - GET /v1/unread-items#200 /meta/since
  - GET /v1/unread-items#200 /meta/truncated_records[]
  - GET /v1/unread-items#200 /meta/truncated_records
  - GET /v1/unread-items#200 /meta/truncated
  - GET /v1/unread-items#200 /meta/until
  - GET /v1/usage-records#200 /data[]/kgs[]
contract_break_reason: "목록이던 객체 찾기 이웃 도달 일괄 읽기 버전 차이 질의 실행 병합 대기열 흔들림 데이터셋 후보의 data가 객체(items, groups, rows, queue, datasets, columns)에서 배열이 되고 그 객체 안의 필드는 meta로 옮겨 간다. 실행과 트라이얼의 번호(run_id, trial_id, id, 경로 {run_id}, {trial_id})가 정수에서 R-000007과 T-000003 같은 글자가 되고, KG 자원의 kg_id가 id로 바뀌며 별칭 alias를 함께 준다. 일곱 경로(GET objects, queries:find, queries:get, queries:neighbors, queries:health, saved-queries/{id}:run, saved-queries/{id}:explain)는 objects:search, GET objects/{id}, GET objects/{id}/links, GET health, KG 경로 밑의 saved-queries로 옮겨 없어진다. 오류 본문은 깨지 않는다. 전부터 있던 멤버는 그대로이고 detail, instance, fix, errors[].message, 412의 current_etag와 changed_fields가 더해진다. 옛 data 객체 안에 있던 필드 가운데 meta로 옮겨 가거나 행의 필드로 내려온 이름은 다음과 같다: flapping_states, from_change_seq, attribute, example_object_ids, flips, object_type, lines_read, to_change_seq, truncated, counts, added, retired, from, change_seq, kg_version_id, attributes, after, after_basis, after_grade, before, before_basis, before_grade, grade_changed, masked, name, display_name, dst_id, entity, src_id, to, count, direction, link_type, meaning, peer_type, basis, grade, link_id, peer_display_name, peer_object_id, step, via_hidden, via_object_id, object_id, resolved_from, approved_at, position, proposal_id, ready, stale, waits_for, has_identity, reasons, score, source, elapsed_ms, next_cursor, reason, deprecated, freshness, age_seconds, expected_seconds, observed_at, state, seen_at, source_ref, unit, value, volatile, evidence, assumed, fact, unknown, min_grade, worst_freshness, oldest_age_seconds, identifiers, scheme, scope, link_counts, out, provenance_refs, valid, not_found, depth, hint, watermark, title 충돌 목록(GET branches/{branch_id}/conflicts)과 안 읽은 항목(GET unread-items)도 data가 배열이 되어 base_set_no, head_set_no, clear, conflicts 객체의 필드(class, item_id, code, message)가 meta와 행의 필드로 옮겨 가고, 안 읽은 항목의 object_types, attributes, feeds, undetermined 묶음은 행 하나하나(kind와 status)가 되며 since, until, lines_read, truncated, truncated_records, ad_hoc_statements는 meta.window로 들어간다. usage-records의 kgs는 문자열의 목록에서 kg와 kg_alias를 가진 객체의 목록이 된다. 이 계약을 쓰는 곳은 이 저장소의 웹, 명령줄, MCP뿐이고 모두 같은 변경에서 옮겼다."
touches_protected:
  - harness/config/api-contract.yaml
  - docs/design-docs/adr/0223-every-list-answers-the-same-way-sort-fields-total-tag-and-batch-get.md
  - docs/design-docs/adr/0225-reject-a-proposal-with-a-reason-audit-lookup-by-period-codes-with-params-and-one-if-match-rule.md
updates_docs:
  - docs/design-docs/rest-api.md
  - docs/design-docs/rest-api-feature-routes.md
  - docs/design-docs/rest-api-resources-data.md
  - docs/design-docs/rest-api-resources-graph.md
  - docs/design-docs/rest-api-walkthroughs.md
  - docs/design-docs/kg-queries.md
  - docs/design-docs/kg-mcp.md
  - docs/design-docs/data-observability.md
  - docs/design-docs/temporary-console.md
  - docs/guides/operate-the-server.md
  - docs/guides/install-on-kubernetes.md
  - docs/guides/connect-agents.md
  - docs/product-specs/requirements-query-api.md
  - docs/product-specs/requirements-web-cli-release.md
  - docs/product-specs/requirements-operations.md
amends:
  - adr: "0223"
    what: 객체 찾기와 이웃, 도달 집합, 일괄 읽기, 버전 차이가 `data.items`가 아니라 `data` 배열로 답하고, 목록의 ETag를 모든 목록으로 넓힌다
  - adr: "0225"
    what: 오류 본문에 `detail`(무슨 일인지), `instance`, `fix`(무엇을 하면 되는지)와 필드 오류의 `message`를 더한다(RFC 9457 멤버는 맨 위 그대로), 412의 `changed_fields`(읽은 때의 내용을 알 때만)
decision_hash: 8babcddbc4c40ec1
---
# ADR-0253 REST API는 목록 모양 하나, 오류 본문 하나, 일마다 경로 하나, 접두사가 붙은 번호를 쓴다

> 이 결정은 계약을 **깬다**. 계약 버전이 아직 `1.0.0-alpha.1`이고 클로즈드 베타라서 지금이 가장 싸다. 깨는 것은 아래 "깨는 변경" 표에 모두 적었고, 읽는 쪽(웹 화면, 명령줄, MCP 도구, 안내서)은 같은 변경에서 모두 옮겼다.

## 맥락

REST API를 처음부터 끝까지 훑어 보니, 같은 일을 하는 길과 같은 것을 나타내는 모양이 경로마다 달랐다. 읽는 쪽이 경로마다 예외 처리를 해야 하고, 새 경로를 만들 때마다 어느 모양을 따를지 다시 정해야 한다. 클라이언트가 늘기 전에(웹 화면, 명령줄, MCP 도구, 다른 시스템의 호출) 하나로 맞춘다.

1. **목록이 세 가지 모양이다.** 레지스트리와 설정 목록은 `data`가 배열이고 `meta.result_complete`가 쪽을 말한다. 객체 찾기, 이웃, 도달 집합, 일괄 읽기, 버전 차이는 `data`가 `{items, ...}` 객체이고 목록 말고도 요약과 대상 객체를 같은 `data`에 섞어 둔다. 질의 실행(`queries:run`, 저장한 질의 실행, 그래프 저장소 질의)은 `data`가 `{columns, rows, truncated, ...}`이다. 병합 대기열과 흔들림 목록, 데이터셋 후보는 `data` 객체의 한 필드(`queue`, `groups`, `datasets`)이다.
2. **오류 본문이 문제 상세 본문(RFC 9457)의 `type`, `title`, `status`와 `code`, `params`뿐이고 말이 없다.** 사람이 읽을 문장(`detail`)과 요청의 경로(`instance`)가 없고, 화면이 코드마다 문구를 따로 만들어야 하며, 명령줄과 에이전트는 무엇이 일어났고 무엇을 하면 되는지를 서버에게서 받지 못한다. 필드 오류(422)의 `errors[]`에는 문구가 없다. 412는 `params.current_etag`만 주고 무엇이 바뀌었는지는 말하지 않는다. 승인 거절(403)은 `params`에 여러 이름으로 흩어져 있다.
3. **같은 일을 하는 경로가 둘이다.** 저장한 질의 실행과 설명은 `/v1/saved-queries/{id}:run`과 `/v1/kgs/{kg}/saved-queries/{id}:run` 둘에 있다. 데이터 건강은 `GET /v1/kgs/{kg}/health`와 `POST /v1/kgs/{kg}/queries:health`, 객체 찾기는 `GET /v1/kgs/{kg}/objects`와 `POST /v1/kgs/{kg}/queries:find`, 객체 하나 읽기는 `GET /v1/kgs/{kg}/objects/{id}`와 `queries:get`, 이웃은 `GET .../objects/{id}/links`와 `queries:neighbors`에 있다. 한쪽에만 있는 기능이 생기고(`queries:get`만 식별자로 읽는다), 한쪽만 고쳐져 어긋난다.
4. **번호의 모양이 자원마다 다르다.** 제안은 `P-000001`, 브랜치는 `B-000001`인데 실행과 트라이얼은 정수(`7`, `3`)이다. KG는 별칭(`main`), 이름, 번호를 요청에 받지만 응답은 어디는 `kg`(번호)만, 어디는 `alias`만 준다.
5. **질의 실행의 결과가 둘이다.** 저장한 질의 실행과 자유 질의는 같은 함수가 쓰지만 `meta.as_of`가 다른 읽기(`find`, `get`)와 다르고(`sealed_version`, `volatile_as_of`가 없고 `watermark`가 있다), `result_complete`에 `total`과 `has_more`가 없다. 행이 많으면 `max_rows`에서 잘리고 이어 읽을 방법이 없다.
6. **상한과 캐시를 계약이 다 말하지 않는다.** 연산 51개가 429를 선언하지 않는다. 목록 19개가 `ETag`와 `304`를 말하지 않는다.

## 결정

### 결정 1. 목록은 `data[]`와 `meta`이다

모든 목록(GET이든 읽기 질문의 POST든)은 `{"data": [...], "meta": {...}}`이다. `data`는 항상 배열이고 `meta.result_complete`가 `total`, `total_relation`, `returned`, `truncated`, `reason`, `next_cursor`, `has_more`를 말한다(총 개수를 세지 않는 목록은 `total`이 null). 목록 말고 있던 것(요약, 대상 객체, 못 찾은 id, 열 이름, 걸린 시간)은 `meta`로 간다. 쪽은 `limit`과 `cursor`로 넘기고, 응답 머리글에 `ETag`가 있고 `If-None-Match`가 맞으면 `304`이다.

| 경로 | 옛 `data` | 새 `data` | 새 `meta`에 더해지는 것 |
|---|---|---|---|
| `POST .../objects:search` | `{items, counts_by_type}` | 찾은 객체의 배열 | `counts_by_type`(요청했을 때) |
| `GET .../objects/{id}/links` | `{object, groups, items, resolved_from}` | 이웃 링크의 배열 | `object`, `groups`(요약), `resolved_from` |
| `POST .../queries:reach` | `{object, items, resolved_from}` | 도달한 객체의 배열 | `object`, `resolved_from` |
| `POST .../objects:batch-get` | `{items, not_found}` | 읽은 객체의 배열 | `not_found` |
| `GET .../graph-versions/{from}/diff/{to}` | `{from, to, counts, items}` | 바뀐 것의 배열 | `from`, `to`, `counts` |
| `POST .../queries:run`, `POST .../saved-queries/{id}:run`, `POST .../graph-store:query` | `{columns, rows, truncated, hint, elapsed_ms}` | 행의 배열(행은 열 순서대로의 값 배열) | `columns`, `elapsed_ms`, `hint` |
| `GET /v1/merge-queue` | `{queue}` | 대기열 항목의 배열 | |
| `GET .../flapping-states` | `{groups, from_change_seq, ...}` | 묶음의 배열 | `from_change_seq`, `to_change_seq`, `lines_read`, `truncated`, `flapping_states` |
| `GET .../dataset-candidates` | `{source, object_type, attribute, datasets}` | 데이터셋 후보의 배열 | `source`, `object_type`, `attribute` |
| `GET /v1/branches/{id}/conflicts` | `{base_set_no, head_set_no, clear, conflicts}` | 충돌의 배열(없으면 빈 배열) | `base_set_no`, `head_set_no`, `clear` |
| `GET /v1/unread-items` | `{object_types, attributes, feeds, undetermined}` | 행의 배열 하나. 행마다 `kind`(`object_type`, `attribute`, `feed`)와 `status`(`unread`, 기록이 잘려서 모르면 `undetermined`) | `window`(전에는 meta 맨 위에 흩어져 있던 `since`, `until`, `lines_read`, `truncated`, `truncated_records`, `ad_hoc_statements`), `definition_set` |

`GET .../health`의 `meta.summary`는 REST와 MCP가 같은 함수로 만들고 `total`, `by_state`, 필터가 고른 자원 수 `matching`, 그 가운데 종류별 `by_kind`를 준다(전에 REST가 잃었던 `matching`과 `by_kind`를 되살렸다). `data` 안에 목록을 담은 객체가 있는 채로 남은 응답이 없도록 계약 시험이 `meta.result_complete`가 있는 응답은 모두 `data[]`임을 지킨다.

목록이 아닌 것(한 자원, 검사 결과, 지표 묶음, 정의의 `schema`, 계보 그래프)은 `data`가 객체인 채로 둔다. 한 자원 안에 목록 필드가 있는 것(`GET /v1/sync-runs/{id}`의 `warnings`)도 자원이므로 그대로다.

### 결정 2. 오류 본문은 문제 상세 본문(RFC 9457) 하나이다

멤버는 모두 본문의 맨 위에 있다. 한 겹 안에 넣지 않는다.

```json
{
  "type": "/v1/problems/conflict.version_mismatch", "title": "Conflict", "status": 412,
  "detail": "The item changed after you read it.",
  "instance": "/v1/objectives/kds-fresh",
  "code": "conflict.version_mismatch", "trace_id": "tr_a1",
  "fix": "Read the item again, merge your change into what is there now and send it with the new ETag.",
  "params": {"item": 0, "item_id": "item-0000000000000001", "current_etag": "\"r2\""},
  "current_etag": "\"r2\"", "changed_fields": ["/threshold/within"]
}
```

- **모든 오류가 같은 모양이다**: 인증(401), 권한(403), 없음(404), 허용하지 않는 메서드(405), 협상(406), 본문 크기와 형식(413, 415), 입력(400, 422, 428), 충돌(409, 412), 한도(429), 서버(500, 503), MCP 입구와 웹훅 입구의 오류와 MCP 도구의 오류까지. 미디어 유형은 전부터 쓰던 `application/problem+json` 그대로이고 계약의 스키마 이름도 `Problem` 그대로이다. 전부터 있던 멤버(`type`, `title`, `status`, `code`, `params`, `trace_id`, `errors`)는 이름도 자리도 그대로이다. 더하는 것은 `detail`, `instance`, `fix`, 필드 오류의 `message`, 412의 `current_etag`와 `changed_fields`이다.
- **`code`는 코드 목록(카탈로그)의 안정된 이름이고, `detail`은 무슨 일이 일어났는지, `fix`는 무엇을 하면 되는지를 서버가 한 문장으로 준다.** 말은 `detail` 하나이고 같은 뜻의 `message` 멤버를 따로 두지 않는다. 카탈로그의 모든 코드가 `detail`과 `fix`의 문구를 가진다. 값이 들어갈 자리는 `{이름}`으로 쓰고 `params`로 채운다. 호출한 쪽이 더 정확한 문장을 가진 오류(`params.message`)는 그 문장을 `detail`로 쓴다. 문구가 비는 코드는 시험이 실패시킨다. 화면은 아는 코드의 한국어 문구를 따로 쓰고, 모르는 코드는 서버의 `detail`과 `fix`를 그대로 보인다. `instance`는 요청한 경로이다(요청 경로가 없는 MCP 도구의 오류에는 없다).
- **422와 필드 오류.** 입력이 잘못되면 같은 모양에 `errors[]`가 있고 항목마다 `pointer`(JSON 포인터), `code`, `message`를 준다(값이 필요한 코드는 `params`도 줄 수 있다). **`errors[].message`는 늘 문장이다.** 코드나 `unknown_field` 같은 짧은 이름이 그대로 나가지 않고(알려진 이유는 문장으로, 모르는 이유는 단어를 풀어서 문장으로 만든다), 시험이 모든 오류 응답에서 `message`가 코드와 같거나 공백 없는 한 낱말이면 실패시킨다. REST와 MCP가 같다.
- **질의가 거절되거나 데이터베이스가 멈추면(`invalid_input.query_failed`) `errors[]`와 `detail`이 이유를 말한다.** 자유 질의(`queries:run`, `queries:explain`)는 `errors[0].pointer`가 `/sql`이고, 저장한 질의의 실행은 그 질의가 가진 SQL이라 `""`이다. `detail`은 서버 안의 거절이면 그 문장("the query is refused: ...")이고, 데이터베이스의 오류이면 SQLSTATE로 만든 안전한 말("a column the query names does not exist" 같은)이다. 데이터베이스가 한 말은 데이터의 값을 담을 수 있으므로 `detail`에 싣지 않는다. 질의의 글이 스키마에 맞지 않는 종류(SQLSTATE 42)의 말은 호출자가 쓴 글의 이름뿐이므로 `params.value`로만 준다.
- **다음에 할 일을 더 잘 아는 오류는 `fix`를 직접 준다.** 번호만 쓴 실행이나 트라이얼 경로는 `404`이고 `fix`가 `R-000007`, `T-000003` 모양을 말한다. 없어진 경로(`/v1/saved-queries/{id}:run|explain`, `queries:find`, `queries:get`, `queries:neighbors`, `queries:health`, `GET .../objects`)를 부르면 `405`나 `404`이고 `fix`가 새 경로를 말한다.
- **412는 `current_etag`를 주고, 서버가 읽은 때의 내용을 알 때만 `changed_fields[]`를 준다.** `current_etag`는 지금 항목의 태그이다(`ETag` 머리글도 같다). `changed_fields[]`는 호출자가 읽은 뒤 바뀐 값의 JSON 포인터이다. 정의 항목(원본, 매핑, 개체 유형 덧입힘, 목표 등 정의 저장소의 모든 종류와 제안의 항목)은 개정을 모두 보관하므로, `If-Match`의 태그(`"r1"`)가 가리키는 개정과 지금 개정을 견줘 실제 차이를 준다. **빈 배열은 "바뀐 값이 없다"는 뜻이다**(되돌려서 내용이 같아진 경우). 이전 모양을 보관하지 않는 자원(시크릿, 권한 부여, 저장한 질의, 그래프 저장소, 알림)과 태그가 그 항목의 어느 개정도 가리키지 않을 때는 **`changed_fields`가 아예 없다.** 없다는 말은 "서버가 모른다"이고, 읽는 쪽은 다시 읽어서 견준다. 모르는데 빈 배열을 주어 바뀐 것이 없다고 말하는 일은 하지 않는다. 시험이 두 경우를 모두 지킨다.
- **403은 모두 `params.missing`을 준다.** `missing`은 호출자에게 모자란 것을 낱말의 배열로 말한다. 역할이 모자란 거절(`permission.role_missing`)은 `required` 가운데 호출자가 갖지 않은 역할이고(하나만 있어도 된다), 범위가 모자란 거절은 모자란 접근의 이름(`no_whole_read`, `type_scope` 등 `reason`), 자기 승인은 `approval_by_another_person`, 가려진 속성은 `attribute_read`, MCP가 받지 않는 토큰은 `viewer_role_only`이다. 코드 목록의 한 곳(`contract.NewErrorAnswer`)이 비어 있으면 채우므로 어느 경로에서 나가도 빠지지 않고, 시험이 모든 403 응답에 `missing`이 있음을 지킨다. 역할 거절은 `required`(필요한 능력이나 역할)와 `held_roles`(호출자가 가진 역할)도 주고 `detail`이 그것을 문장으로 말한다. 승인 거절의 헬퍼가 만드는 오류가 같은 모양으로 나간다(ADR-0252).
- **MCP 입구의 401도 `instance`를 주고, 명령줄은 `params`가 없는 오류(401)에서도 `detail`을 보인다.**
- **사람의 토큰으로 `/mcp`를 부른 403(`permission.mcp_not_allowed`)도 다른 403처럼 `required`(`["viewer"]`)와 `held_roles`(토큰이 가진 역할)를 준다.** 역할 거절이 `required`와 `held_roles`를 말하는 함수(`kgread.RoleParams`)를 게이트의 `permission.role_missing`과 이 거절이 함께 쓴다. `missing`은 그대로 더해진다.
- **필드 오류의 `message`는 구절로 쓴 이유도 문장으로 낸다.** 첫 글자는 대문자이고 끝에는 마침표가 있다(`FieldMessage`가 한 곳에서 한다). `POST /v1/grants`와 토큰 발급의 역할 오류는 "The role ... is not one of the eight roles: admin, ..."처럼 어떤 역할이 되는지까지 말한다.
- **없는 것의 404 글은 "The {resource} {id} does not exist, or you may not read it."이다.** 읽을 수 없는 것과 없는 것이 같게 보이는 것은 그대로이고, 글이 그것을 말한다. 없는 트라이얼(`T-000009`)은 소스가 아니라 `trial-ingest`가 없다고 답한다.
- **`blocked.proposal`의 `blockers`**, `conflicts`, `problems`는 `params`에 있고, 코드 목록이 키를 적는다(ADR-0225 결정 3 그대로).
- 429는 `Retry-After`와 `RateLimit` 머리글을 준다(전부터 그렇고, 이제 계약이 선언한다).

### 결정 3. 일마다 경로 하나이다

없애는 경로와 바뀌는 경로는 아래 "없애거나 바꾸는 경로" 표에 모두 있다. 원칙은 이렇다.

- **저장한 질의의 실행과 설명은 KG의 경로 밑에만 있다.** 실행은 어느 KG를 읽는지가 있어야 뜻이 있으므로 `POST /v1/kgs/{kg}/saved-queries/{query_id}:run|explain`이다. 정의를 쓰고 읽는 `/v1/saved-queries`(정의는 KG에 묶이지 않는다)는 그대로이다. 저장하는 쪽의 규칙은 ADR-0208 그대로이다: 데이터 폴더(`-store-data-dir`)가 있는 서버는 **폴더가 새것이고 비어 있어도** 저장한 질의의 저장과 삭제를 제안으로 받아 검토에서 기다리게 한다(`202`). 바로 병합되는 것은 `-solo-approval`을 켠 서버에서 `approver` 역할의 사람이 저장할 때(`201`)뿐이다. 데이터 폴더가 없는 서버만 정의 저장소가 없으므로 질의를 표에 바로 저장한다(`201`). 새 설치의 첫 질의만 제안을 건너뛰던 틈(폴더에 정의 파일이 아직 없으면 표에 바로 저장했다)은 닫았다. 본문의 `kg`는 없앤다.
- **건강은 `GET /v1/kgs/{kg}/health`만 있다.** `queries:health`가 받던 `states`와 `limit`은 목록의 `filter[health_state][in]`과 `limit`이 받는다.
- **객체를 찾는 길은 `POST /v1/kgs/{kg}/objects:search` 하나이다.** `GET .../objects`와 `queries:find`를 합친다. 합치는 쪽을 POST로 고른 이유는 찾기의 조건이 속성 여러 개, 식별자, 값 목록, 시점을 한꺼번에 받고 값 목록이 길어지면 주소에 담을 수 없기 때문이다. 요청과 응답의 필드는 `queries:find`의 것을 그대로 쓰고 읽기만 하므로 안전한 POST이다(`Idempotency-Key` 없음). 객체 하나는 `GET .../objects/{object_id}`, 이웃은 `GET .../objects/{object_id}/links`로 읽는다(`queries:get`, `queries:neighbors`를 없앤다). 식별자(`scheme:value`)로 한 객체를 읽는 일은 `objects:search`의 `identifier`가 한다.

### 결정 4. 번호의 모양이 같다

- **실행은 `R-000007`, 트라이얼은 `T-000003`이다.** 제안(`P-`)과 브랜치(`B-`)와 같은 형이다. 저장은 정수 그대로(마이그레이션 없음)이고 API 표면만 글자이다. 경로 `{run_id}`와 `{trial_id}`, 응답의 `id`, `run_id`, 오류의 `params.run_id`, 이벤트와 타임라인의 참조, 감사 기록이 모두 접두사가 붙은 글자이다. 번호만 쓰거나(`7`) 접두사가 틀리면 `404 not_found.resource`이고 `fix`가 `R-000007` 모양을 말한다. 읽기는 자릿수 맞춤 없이(`R-7`)도 받는다.
- **요청의 `kg`는 별칭, 이름, 번호를 모두 받는다.** 경로 `{kg}`, 본문의 `kg`, 질의 문자열의 `kg`가 같다.
- **응답은 KG를 가리킬 때 번호와 별칭을 둘 다 준다.** KG 자원은 `id`(전의 `kg_id`), `alias`, `name`이다. KG를 가리키는 다른 모든 응답은 `data`에서도 `meta`에서도 `kg`(번호)와 `kg_alias`(`main`이나 null)이다. 요청에 쓴 말을 되돌려 주지 않는다(`main`으로 불렀어도 `kg`는 번호이다). 해당하는 곳은 `as_of`, 실행, 트라이얼, 소스의 `last_run`, 알림(목록의 `data[].kg`와 `meta.kg`), 감사 기록, 이벤트(`kg`와 `data.kg`, 목록과 스트림), 건강과 객체 목표와 흔들림과 지표 질문의 `meta`, 정의 상태의 `kgs[]`, 가장자리 정의의 `kgs[]`, 저장한 질의의 `checked_kg`(`checked_kg_alias`), 서버 정보의 `kgs[]`, 정의 승인의 `kg`, 사용 기록의 `kgs[]`(전에는 별칭과 번호가 섞인 문자열 목록이었고 이제 `{kg, kg_alias}`의 목록이며 같은 KG는 한 번만 나온다)이다. 정의 계보의 `data.kg`는 KG 자원 모양(`id`, `alias`)이다. 남기는 것: 권한 부여의 `scope.kgs`(부여를 쓴 그대로의 선택자 목록이다)와 오류의 `params.kg`(요청이 말한 것)이다.
- **KG를 가리키는 말을 푸는 곳은 하나이다.** `kgread.ResolveKG`가 별칭, 이름, 번호를 번호와 별칭으로 풀고, REST는 호출마다 한 번씩 풀어 쓰는 `call.kgRef`와 `putKG`가, MCP는 `ToolDeps.kgName`이 쓴다. 풀 수 없는 KG(지워진 KG를 가진 옛 기록)는 기록에 적힌 말을 그대로 주고 별칭은 null이다. 감사 기록은 쓸 때 번호로 적고, 별칭으로 적힌 옛 줄은 읽을 때 같은 길로 푼다. 계약은 응답의 `kg` 옆에 `kg_alias`(`checked_kg` 옆은 `checked_kg_alias`)를 선언하고, 계약 시험이 계약의 모든 응답 스키마에서 그것을 지킨다. 응답을 계약에 맞는지 보는 모든 시험(`ValidateResponse`)은 `kg`가 문자이면 옆에 `kg_alias`가 있고 `main`이 아님을 함께 지킨다. 별칭으로 부른 호출과 번호로 부른 호출의 응답이 같다는 것은 `rcs_kgref_test`와 MCP 시험이 지킨다.

### 결정 5. 질의 실행의 결과가 같은 모양이고 쪽을 넘긴다

저장한 질의의 실행과 자유 질의의 실행(그래프 저장소 질의도)은 같은 한 함수가 `meta`를 만든다. `meta.as_of`는 다른 읽기와 같은 필드(`kg`, `kg_alias`, `generation`, `change_seq`, `sealed_version`, `pinned`, `volatile_as_of`)이고 `meta.result_complete`는 결정 1의 모양이다.

SQL 결과는 `limit`(쪽 크기)과 `cursor`로 쪽을 넘긴다. 커서는 읽던 시점(`generation`, `change_seq`)과 질의의 지문과 다음 위치를 담고, 다음 쪽은 같은 시점에서 읽는다. 서버가 한 번에 읽는 행의 상한(전부터 있는 `RESTMaxRows`)을 넘는 쪽은 만들지 않고 `truncated: true`와 `reason`으로 말한다. `reason`은 늘 코드(`row_limit`)이고, 무엇을 하면 되는지의 문장은 `meta.hint`가 준다(행이 하나이면 "1 row"로 단수이다). `max_rows`는 전체 상한을 낮추는 값으로 남는다.

### 결정 6. 429와 ETag를 계약이 모두 말한다

- **모든 연산이 `429`를 선언한다**(공통 응답 `TooManyRequests`, `Retry-After`와 `RateLimit` 머리글). 로그인이 필요 없는 길(`/v1/health/*`, `/v1/problems/{code}`)도 호출자 주소 단위의 한도를 받는다. 점검용 호출은 한도 안에서 충분하다.
- **모든 목록에 `ETag`와 `304`가 있다.** 본문의 해시이고, 같은 요청을 `If-None-Match`로 다시 보내면 `304`이다. 지금까지 없던 목록 19개(사용자, 토큰, 시크릿, 권한 부여, 저장한 질의 정의, 이벤트, 감사 기록, 사용 기록, 개정 목록, 그래프 저장소 등)를 모두 더한다. 이벤트 목록은 새 이벤트가 오면 해시가 바뀌므로 `since`로 이어 읽는 쓰임은 그대로이다.

### 결정 7. 읽는 쪽을 같은 변경에서 모두 옮긴다

MCP 도구도 REST와 같은 규칙을 따른다. 목록은 `data`가 행의 배열이고 목록 곁에 있던 것은 `meta`에 있다(`kg_find`, `kg_neighbors`, `kg_reachable`, `kg_health`의 상태별 `summary`, `kg_duplicates`의 `total`과 `next_cursor`, `kg_cypher`와 저장한 질의 도구 `q_*`의 `columns`와 `elapsed_ms`). 한 가지를 읽는 답은 `data`가 그 객체 하나이다(`kg_get`, 후보 하나, 자원 하나의 건강, `kg_quality`). 질의 결과의 `meta`는 읽은 지점과 완전한지를 다른 읽기 도구와 같은 키(`kg`, `kg_alias`, `generation`, `change_seq`, `result_complete`, `truncated`, `returned`, `next_cursor`)로 말한다. 모든 읽기 도구의 `meta.kg`는 번호이고 `meta.kg_alias`가 별칭이다(요청에 쓴 말을 되돌려 주지 않는다). 서버 없는 명령줄 `ingest run -json`의 `kg`도 번호이고 `kg_alias`가 별칭이다(글 출력은 플래그에 쓴 이름을 그대로 보인다). `kg_cypher`와 `q_*`의 `meta.elapsed_ms`는 `detail`과 상관없이 늘 있다. 이것은 REST의 `meta.as_of`와 `meta.result_complete`를 MCP가 늘 써 온 짧은 모양으로 줄인 것이다.

"진입점 표"가 모든 경로 묶음과 읽는 쪽의 칸을 가진다. 칸마다 옛 모양과 새 모양, 그것을 지키는 시험을 적었다. 옛 모양을 읽거나 쓰는 코드를 남기지 않는다.

## 진입점 표

읽는 쪽은 웹 화면(`apps/web`), 명령줄(`praxium`), MCP 도구(`/mcp`의 읽기 도구), 안내서(`docs/guides`와 설계 문서)이다. 칸은 `옛 → 새`이다. 'X'는 그 읽는 쪽이 그 경로를 쓰지 않는다는 뜻이다.

| 묶음 | 경로 | 웹 화면 | 명령줄 | MCP 도구 | 안내서 | 시험 |
|---|---|---|---|---|---|---|
| 객체 찾기 | `GET .../objects`, `queries:find` → `POST .../objects:search`, `data.items` → `data[]` | 객체 목록과 유형 요약(`useObjectPage`, 개요): `askFind` → `searchObjects`, `answer.data.items` → `answer.data` | `query find`: `/queries:find`와 `data.items` → `/objects:search`와 `data[]` | `kg_find`: `data{counts_by_type, items}` → `data[]`, `meta.counts_by_type` | REST 설계 문서 3-4, 3-5, 질의 문서, 에이전트 안내서 | `rcs_contract_test`, `rcs_cli_test`, `rcs_mcp_test`, `rcs-screen.test.tsx` |
| 객체 하나 | `queries:get` → `GET .../objects/{id}` | 객체 화면(`useObject`): `askGet` → `getObject` | `query get`: `/queries:get` → `/objects/{id}`(식별자는 `objects:search`로 id를 찾은 뒤) | `kg_get`: 같은 모양(한 자원이라 `data`는 객체) | 질의 문서 | `rcs_routes_test`, `rcs_cli_test`, `rcs-screen.test.tsx` |
| 이웃 | `queries:neighbors` → `GET .../objects/{id}/links` | 객체 화면의 이웃 표(`useNeighbors`): `askNeighbors` → `listObjectLinks`, `data.items`와 `data.groups` → `data[]`와 `meta.groups` | `query neighbors`: `/queries:neighbors` → `/objects/{id}/links` | `kg_neighbors`: `data{object, groups, items}` → `data[]`와 `meta` | 질의 문서 | `rcs_contract_test`, `rcs_cli_test`, `rcs_mcp_test`, `rcs-screen.test.tsx` |
| 도달 집합, 일괄 읽기 | `data.items` → `data[]`, `meta.not_found` | 객체 목록의 행 상세(`batchGetObjects`): `answer.data.items` → `answer.data` | X | `kg_reachable`: `data{object_id, items}` → `data[]`와 `meta` | 질의 문서 | `rcs_contract_test`, `rcs_mcp_test`, `rcs-screen.test.tsx` |
| 버전 차이 | `data.items` → `data[]`, `meta.from/to/counts` | X | X | X | REST 설계 문서 | `rcs_contract_test` |
| 질의 실행 | `queries:run`, `saved-queries/{id}:run`, `graph-store:query`: `data{columns, rows}` → `data[]`와 `meta.columns`, `meta.as_of`, `cursor` | X | X | `kg_cypher`, 저장한 질의 도구 `q_*`: `data{columns, rows, truncated, elapsed_ms}` → `data[]`와 `meta.columns`, `meta.truncated`, `meta.elapsed_ms`, 읽은 지점 `meta.kg/generation/change_seq`(`kg_cypher`는 `graph`, `applied_seq`) | 서버 운영 안내서, MCP 설계 문서 | `rcs_queryrun_test`, `rcs_mcp_test` |
| 저장한 질의 | `/v1/saved-queries/{id}:run|explain` → `/v1/kgs/{kg}/saved-queries/{id}:run|explain`, 본문 `kg` 없음 | X | X | 저장한 질의 도구는 경로를 쓰지 않는다(같은 서비스) | 서버 운영 안내서, REST 설계 문서 | `rcs_routes_test`, `rcs_queryrun_test` |
| 건강 | `queries:health` → `GET .../health` | X | X | `kg_health`: `data{summary, items}` → `data[]`와 `meta.summary`, 자원 하나는 `data{resource}` → `data`(객체). `kg_quality`는 REST처럼 한 객체라 `data{measured, series}` 그대로 | 데이터 관측 문서, MCP 설계 문서 | `rcs_routes_test`, `rcs_mcp_test` |
| 중복 후보 | 도구만 있다(`kg_duplicates`) | X | X | `kg_duplicates`: `data{items}` → `data[]`와 `meta.total`, `meta.next_cursor`, 후보 하나는 `data{candidate}` → `data`(객체) | MCP 설계 문서 | `rcs_mcp_test` |
| 병합 대기열, 흔들림, 데이터셋 후보 | `data{queue}`, `data{groups}`, `data{datasets}` → `data[]` | X | X | X | 설계 문서 | `rcs_contract_test` |
| 실행과 트라이얼 번호 | `7` → `R-000007`, `3` → `T-000003` | 실행 목록과 화면의 경로, 시작과 취소와 확인과 버림(`run.id`, `runNumber`) | `ingest`가 서버 응답의 실행 번호를 보이고 `-json`에 싣는 곳, 트라이얼 | X | 서버 운영 안내서, Kubernetes 안내서의 `curl` 예 | `rcs_ids_test`, `rcs-screen.test.tsx`, `rcs_cli_test` |
| KG 번호와 별칭 | `kg_id` → `id`, 모든 `kg` 옆에 `kg_alias`(요청의 말을 되돌려 주지 않는다) | KG 목록(`KgsScreen`, `RunsScreen`): `kg.kg_id` → `kg.id` | `kg list`, `kg show` | `kg_whoami`, 읽기 도구의 `meta.kg` 옆의 별칭 | REST 설계 문서 3-15 | `rcs_ids_test`, `rcs_cli_test`, `rcs-screen.test.tsx` |
| 오류 본문 | `{type, title, status, code, params, trace_id, errors}` → 같은 멤버에 `detail`, `instance`, `fix`, `errors[].message`를 더하고 412에 `current_etag`와 `changed_fields`(읽은 때의 내용을 알 때만)를 더한다 | `ApiError`와 오류 문구(`describeError`)가 새 멤버를 읽고, 모르는 코드는 `detail`과 `fix`를 보인다. `changedFields`가 없으면 "모른다"이다 | `ProblemError`가 새 멤버를 읽고 글에 `fix`를 더한다 | MCP 입구의 오류(401 등)와 도구 오류가 같은 본문이다 | REST 설계 문서 3-9 | `rcs_errors_test`, `conflict_fields_test`, `rcs_cli_test`, `rcs_mcp_test`, `rcs-screen.test.tsx` |
| 429와 ETag | 모든 연산에 `429`, 모든 목록에 `ETag`/`304` | 목록 읽기가 `If-None-Match`를 보낼 수 있다(바뀌는 것 없음) | X | X | REST 설계 문서 3-3 | `rcs_contract_test` |

## 없애거나 바꾸는 경로

| 옛 경로 | 새 경로 | 바뀌는 것 |
|---|---|---|
| `GET /v1/kgs/{kg}/objects` | `POST /v1/kgs/{kg}/objects:search` | 쿼리 `filter[...]`, `sort`, `fields`가 본문의 `attributes`, `object_type`, `identifier`, `sort`, `fields`로 간다 |
| `POST /v1/kgs/{kg}/queries:find` | `POST /v1/kgs/{kg}/objects:search` | 이름만 바뀐다. 응답은 `data[]` |
| `POST /v1/kgs/{kg}/queries:get` | `GET /v1/kgs/{kg}/objects/{object_id}` | 본문이 `include`와 시점의 쿼리가 된다. 식별자로 읽기는 `objects:search` |
| `POST /v1/kgs/{kg}/queries:neighbors` | `GET /v1/kgs/{kg}/objects/{object_id}/links` | 본문이 `link_type`, `meaning`, `peer_type`, `direction`, `max_steps`, `sort`, `fields`의 쿼리가 된다 |
| `POST /v1/kgs/{kg}/queries:health` | `GET /v1/kgs/{kg}/health` | `states`가 `filter[health_state][in]`이 된다 |
| `POST /v1/saved-queries/{query_id}:run` | `POST /v1/kgs/{kg}/saved-queries/{query_id}:run` | 본문의 `kg`는 경로가 된다 |
| `POST /v1/saved-queries/{query_id}:explain` | `POST /v1/kgs/{kg}/saved-queries/{query_id}:explain` | 같다 |

## 깨는 변경

`breaks_contract`가 하네스가 잡은 항목을 모두 싣는다(경로 7개 제거, 목록 응답 모양, 번호의 형, 필드 이름 `kg_id`). 하네스가 잡지 못하는 것은 여기에 적는다: 같은 이름의 응답 필드가 목록의 `data`에서 `meta`로 옮겨 간다. 병합 대기열, 흔들림 목록, 데이터셋 후보는 `limit`과 `cursor`로 쪽을 넘기게 된다. MCP 도구 `kg_health`, `kg_duplicates`, `kg_cypher`, 저장한 질의 도구 `q_*`의 `data`가 객체에서 배열(또는 자원 하나의 객체)로 바뀐다. 이 계약을 쓰는 곳은 이 저장소의 읽는 쪽뿐이고(웹, 명령줄, MCP), 모두 같은 변경에서 옮겼다.

같은 이름의 값이 달라지는 것도 있다. 응답의 `meta.kg`와 `data[].kg`가 요청에 쓴 말(`main`)이 아니라 KG의 번호가 되고 별칭은 `kg_alias`가 준다. 사용 기록의 `kgs`는 문자열의 목록에서 `{kg, kg_alias}`의 목록이 된다. 명령줄 `ingest run`은 실행 번호를 `R-000007` 모양으로 보이고(`-json`의 `run`도 같다), `-json`의 `kg`는 번호이고 `kg_alias`가 더해진다. 저장한 질의 실행의 `meta.result_complete.reason`은 문장이던 것이 코드(`row_limit`)가 되고 문장은 `meta.hint`로 간다.

**오류 본문은 깨지 않는다.** 전부터 있던 멤버(`type`, `title`, `status`, `code`, `params`, `trace_id`, `errors[]`의 `pointer`와 `code`)는 이름도 자리도 그대로이고, 더하는 멤버(`detail`, `instance`, `fix`, `errors[].message`, 412의 `current_etag`와 `changed_fields`)는 읽는 쪽이 몰라도 된다. 미디어 유형 `application/problem+json`과 스키마 이름 `Problem`도 그대로이다.

## 완료 기준

1. 진입점 표의 모든 칸에서 옛 모양을 읽거나 쓰는 코드가 없다(옛 경로, `data.items`, `kg_id`, 정수 실행 번호를 찾는 검색이 0건이다. 옛 모양을 말하는 ADR과 기록은 제외).
2. 계약 시험이 계약의 모든 연산과 서버의 모든 경로를 훑는다: 목록은 `data[]`와 `meta`이다. 선언한 오류 응답과 실제로 낸 오류가 모두 새 본문이고 `fix`가 있다. 모든 연산이 `429`를 선언한다. 없앤 경로는 계약에도 서버에도 없다.
3. 읽는 쪽마다 끝에서 끝까지 시험이 하나 있다: 웹 화면의 컴포넌트, 명령줄, MCP 도구.
4. 모든 바뀐 패키지의 Go 시험이 PostgreSQL까지 통과하고 웹 시험이 통과한다. `run-all`이 `ALL CHECKS PASSED`이다.
5. 안내서와 REST 설계 문서, 경로 표가 새 모양을 말한다.

## 이유

- 한 모양이면 읽는 쪽이 한 번 짜고 끝난다. `data[]`와 `meta`는 이미 대부분의 목록이 쓰던 모양이라 가장 많은 코드를 건드리지 않는 쪽으로 맞춘다.
- 서버가 `detail`과 `fix`를 주면 명령줄과 에이전트와 다른 시스템이 코드를 해석하는 사전을 따로 갖지 않아도 된다. 화면은 한국어 문구를 따로 쓰므로 코드는 그대로 안정된 이름이다.
- 번호에 접두사가 있으면 아무 데서나 읽어도 무엇의 번호인지 안다(`R-`은 실행, `T-`는 트라이얼, `P-`는 제안). 정수 하나가 모든 자원에서 같아 보이는 일이 없다.
- 일마다 경로가 하나면 문서와 권한과 한도와 감사가 한 곳에 있다. 같은 일을 하는 두 길 중 한쪽만 기능이 늘어나는 일이 끝난다.

## 대안과 기각 사유

- **옛 경로를 한 버전 더 두고 `Deprecation` 머리글을 단다.** 이 계약의 읽는 쪽은 이 저장소 안에 있고 같은 변경에서 모두 옮기므로 이중 경로를 두면 같은 일을 두 길로 하는 문제가 그대로 남는다. 기각.
- **`objects:search` 대신 `GET .../objects`를 하나로 둔다.** `filter[속성][연산]=값`의 주소 문법은 값 목록이 길어지거나 식별자와 속성 여러 개를 함께 걸면 주소 길이와 로그 노출이 문제이고, 세 읽는 쪽이 이미 본문을 쓴다. 기각. 대신 `GET .../objects/{id}`와 `.../links`는 그대로 GET이다(자원 하나와 그 하위 목록이라 주소로 충분하다).
- **오류 본문을 `error{code, message, fix, ...}` 한 겹 안에 넣는다.** 모양은 하나가 되지만 RFC 9457을 따르는 일반 HTTP 라이브러리와 도구가 `type`, `title`, `detail`을 읽지 못하고, 이미 있는 멤버의 자리가 모두 바뀌어 깨는 것이 커진다. 기각. 대신 RFC 9457의 멤버를 맨 위에 두고 `code`, `fix`, `params`, `errors[]`, `trace_id`를 확장 멤버로 두어 전부터 있던 멤버를 그대로 둔다.
- **`message`와 `detail`을 둘 다 둔다.** 같은 말이 두 곳에 있으면 한쪽만 고쳐져 어긋난다. 말은 RFC 9457의 `detail` 하나이다. 기각.
- **알 수 없는 412에도 `changed_fields: []`를 준다.** 빈 배열은 "바뀐 것이 없다"로 읽히고 읽는 쪽이 아무것도 안 해도 된다고 믿게 된다. 서버가 모르면 멤버를 없앤다. 기각.
- **실행과 트라이얼의 저장을 문자열로 바꾼다.** 마이그레이션과 모든 읽는 코드가 바뀌어 위험이 크고 얻는 것이 없다. 표면만 바꾼다. 기각.

## 결과

- 계약의 연산은 `queries:*`가 줄고 `objects:search`가 생겨 한 개 줄어든다(216개 → 210개: 일곱 개를 없애고 하나를 더한다). 새 경로의 이름과 새 모양은 같은 변경에서 계약, 서버, 웹 생성 코드, 안내서가 함께 바뀐다.
- 새 경로를 만드는 일은 이 ADR의 규칙을 따른다: 목록은 `data[]`, 오류는 문제 상세 본문(`detail`과 `fix` 포함), 번호는 접두사, 일마다 경로 하나. MCP 도구도 같다.
- 남는 위험: `changed_fields`는 서버가 읽은 때의 내용을 알 수 있는 항목(정의 항목의 개정 이력)에서만 온다. 나머지 자원은 멤버가 없고 읽는 쪽이 다시 읽어서 견주어야 한다. 시크릿, 권한 부여, 저장한 질의, 그래프 저장소, 알림이 이전 모양을 보관하게 되면 같은 방식으로 더할 수 있다.
