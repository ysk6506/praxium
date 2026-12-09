package ingestsvc

import "github.com/ysk6506/praxium/backend/internal/ingest"

// AdapterInfo is what one adapter of the sources is, for a person who writes a source definition (REQ-485): the fields of its
// connection and of its datasets, the kinds of authentication and of pagination it reads, and what it can do. It is fixed by the
// build and holds no value of any source.
type AdapterInfo struct {
	ID, Name string
	// RunsOnServer says that a server started with -source-ingestion reads sources of this adapter: the file adapter has no input
	// folder on a server yet (the command line reads files).
	RunsOnServer bool
	// ConnectionFields are the fields of the connection of a source, DatasetFields those of a dataset that are the adapter's own.
	ConnectionFields, DatasetFields []string
	// AuthKinds, PaginationKinds and Parsers are what the adapter reads; empty for an adapter that has none.
	AuthKinds, PaginationKinds, Parsers []string
	// Capabilities are what the adapter can do, as short stable names.
	Capabilities []string
}

// Adapters are the adapters of this build, in the order of their ids.
func Adapters() []AdapterInfo {
	return []AdapterInfo{
		{ID: ingest.AdapterFile, Name: "File", RunsOnServer: false,
			DatasetFields: []string{"parser", "delimiter", "sheet", "natural_key", "columns"},
			Parsers:       []string{ingest.ParserCSV, ingest.ParserJSONLines, ingest.ParserXLSX},
			Capabilities:  []string{"full_snapshot"}},
		{ID: ingest.AdapterHTTP, Name: "HTTP API", RunsOnServer: true,
			ConnectionFields: []string{"base_url", "ca_pem", "tls", "timeout_seconds", "requests_per_second", "headers", "auth", "max_response_bytes", "max_retry_wait_seconds"},
			DatasetFields:    []string{"request", "records_path", "pagination", "post_reads", "response_format", "parent", "natural_key", "columns"},
			AuthKinds:        []string{ingest.AuthNone, ingest.AuthBearer, ingest.AuthBasic, ingest.AuthHeader, ingest.AuthTokenRequest, ingest.AuthCustom},
			PaginationKinds:  []string{ingest.PageNone, ingest.PagePage, ingest.PageOffset, ingest.PageCursor, ingest.PageNextURL, ingest.PageLinkHeader},
			Capabilities:     []string{"full_snapshot", "pagination", "post_reads", "token_request"}},
		{ID: ingest.AdapterPostgres, Name: "PostgreSQL", RunsOnServer: true,
			ConnectionFields: []string{"host", "port", "database", "credential", "sslmode", "connect_timeout_seconds", "statement_timeout_seconds", "lock_timeout_seconds"},
			DatasetFields:    []string{"table", "sql", "key_collation", "natural_key", "columns"},
			Capabilities:     []string{"full_snapshot", "table", "sql"}},
	}
}
