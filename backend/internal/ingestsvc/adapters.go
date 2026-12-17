package ingestsvc

import (
	"slices"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// AdapterInfo is what one adapter of the sources is, for a person who writes a source definition (REQ-485): the fields of its
// connection and of its datasets, the kinds of authentication and of pagination it reads, and what it can do. It is fixed by the
// build and holds no value of any source.
type AdapterInfo struct {
	ID, Name string
	// RunsOnServer says that a server started with -source-ingestion reads sources of this adapter: the file adapter reads the input
	// folder of the server (-source-inbox, REQ-447), so a server started without one reads no file source.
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
		{ID: ingest.AdapterFile, Name: "File", RunsOnServer: true,
			ConnectionFields: []string{"files"},
			DatasetFields:    []string{"parser", "delimiter", "line_template", "sheet", "natural_key", "columns"},
			Parsers:          []string{ingest.ParserCSV, ingest.ParserJSONLines, ingest.ParserXLSX, ingest.ParserLines},
			Capabilities:     []string{"full_snapshot"}},
		{ID: ingest.AdapterHTTP, Name: "HTTP API", RunsOnServer: true,
			ConnectionFields: []string{"base_url", "ca_pem", "tls", "timeout_seconds", "requests_per_second", "max_concurrent_requests", "follow_scope", "headers", "auth", "max_response_bytes", "max_retry_wait_seconds", "max_dataset_bytes", "max_run_seconds"},
			DatasetFields:    []string{"request", "records_path", "pagination", "post_reads", "response_format", "parent", "natural_key", "columns"},
			AuthKinds:        []string{ingest.AuthNone, ingest.AuthBearer, ingest.AuthBasic, ingest.AuthHeader, ingest.AuthTokenRequest, ingest.AuthCustom},
			PaginationKinds:  []string{ingest.PageNone, ingest.PagePage, ingest.PageOffset, ingest.PageCursor, ingest.PageNextURL, ingest.PageLinkHeader},
			Capabilities:     []string{"full_snapshot", "pagination", "post_reads", "token_request"}},
		{ID: ingest.AdapterPostgres, Name: "PostgreSQL", RunsOnServer: true,
			ConnectionFields: []string{"host", "port", "database", "credential", "sslmode", "connect_timeout_seconds", "statement_timeout_seconds", "lock_timeout_seconds"},
			DatasetFields:    []string{"table", "sql", "key_collation", "natural_key", "columns"},
			Capabilities:     []string{"full_snapshot", "table", "sql"}},
		{ID: ingest.AdapterKafka, Name: "Kafka", RunsOnServer: true,
			ConnectionFields: []string{"kafka.brokers", "kafka.group", "kafka.start", "kafka.tls", "kafka.sasl"},
			DatasetFields:    []string{"topic", "natural_key", "columns"},
			Capabilities:     []string{"stream_read", "consumer_group", "sasl"}},
	}
}

// ColumnStat is what the rows of a sample say of one column (ingest.ColumnStat), under a name the routes can use without the package of the rules.
type ColumnStat = ingest.ColumnStat

// CapabilityFullRead is what a dataset can do now: be read whole, from the beginning to the end (REQ-484). The reading of what changed,
// of where a run left off and of one record by its key are named by the design and not made yet.
const CapabilityFullRead = "full_read"

// The other capabilities of a dataset (REQ-484, REQ-486, ADR-0200). CapabilityIncrementalRead is that the dataset is read after a cursor (its receive_mode is
// incremental, ADR-0189), and CapabilityPostRead that it is read with POST (post_reads), which is not sent again when it fails. CapabilityResumeRead (go on from
// the token of a page) and CapabilityKeyedRead (one record by its key) are named so that a port can be made for them, and no adapter says them yet.
const (
	CapabilityIncrementalRead = "incremental_read"
	CapabilityPostRead        = "post_read"
	CapabilityResumeRead      = "resume_read"
	CapabilityKeyedRead       = "keyed_read"
	// CapabilityStreamRead is that the dataset is read from a topic by the server all the time (adapter kafka, ADR-0231); a run reads none of it.
	CapabilityStreamRead = "stream_read"
)

// DatasetCapabilities are what a dataset of a source can do. The server works them out from the adapter and the settings of the dataset;
// a definition never says them (a document that has the field is refused as one that has an unknown field). They are not the abilities of
// a role (edit_definitions and the like).
func DatasetCapabilities(adapter string, ds ingest.Dataset) []string {
	if adapter == ingest.AdapterKafka {
		return []string{CapabilityStreamRead}
	}
	out := []string{CapabilityFullRead}
	if ds.IsIncremental() && adapter != ingest.AdapterFile {
		out = append(out, CapabilityIncrementalRead)
	}
	if ds.PostReads || (ds.Request != nil && ds.Request.Method == ingest.MethodPost) || stepsPost(ds) {
		out = append(out, CapabilityPostRead)
	}
	return out
}

// SourceDatasetCapabilities is DatasetCapabilities for a dataset of the source: a dataset that reads a step of a read of the source reads with
// POST when a step of that read is a POST (ADR-0251), which its own fields do not show.
func SourceDatasetCapabilities(src ingest.Source, ds ingest.Dataset) []string {
	caps := DatasetCapabilities(src.Adapter, ds)
	if ds.Read == "" || slices.Contains(caps, CapabilityPostRead) {
		return caps
	}
	for _, rd := range src.Reads {
		if rd.ID == ds.Read && (rd.PostReads || stepsSendPost(rd.Steps)) {
			return append(caps, CapabilityPostRead)
		}
	}
	return caps
}

// stepsPost says that a step of the dataset's own steps sends a POST.
func stepsPost(ds ingest.Dataset) bool { return stepsSendPost(ds.Steps) }

func stepsSendPost(steps []ingest.Step) bool {
	for _, st := range steps {
		if st.Request != nil && st.Request.Method == ingest.MethodPost {
			return true
		}
	}
	return false
}
