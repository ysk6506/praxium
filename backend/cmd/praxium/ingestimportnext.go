package main

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// printImportNext says what comes after the import stored the definitions: for a source a server reads (http, postgres) how the server
// follows them and a run is started, for a file source that praxium ingest run still reads its files.
func printImportNext(out io.Writer, f importFlags, docs []importDoc) {
	if serverReads(docs) {
		printServerNext(out, docs[0].id, f.server.endpoint != "")
		return
	}
	fmt.Fprintln(out, "ingest import only stores the definitions; praxium ingest run still reads its -source and -mapping files.")
}

// serverReads says whether the source of the documents is one a server reads (an http or a postgres adapter): its definition is the
// first of the documents, as readImportFiles makes them.
func serverReads(docs []importDoc) bool {
	if len(docs) == 0 || docs[0].kind != ingest.ItemKindSource {
		return false
	}
	var head struct {
		Adapter string `json:"adapter"`
	}
	return json.Unmarshal(docs[0].body, &head) == nil && (head.Adapter == ingest.AdapterHTTP || head.Adapter == ingest.AdapterPostgres)
}

// printServerNext tells what comes after the definitions of a source that a server reads (http, postgres) are stored: the server
// follows them (at once when the import named it with -endpoint) and a run of the source is started with the REST route, since
// praxium ingest run reads files only (the address and the token are made up).
func printServerNext(out io.Writer, sourceID string, followed bool) {
	fmt.Fprintf(out, "ingest import only stores the definitions, and praxium ingest run reads files only: a source of this kind is read by a server started with -source-ingestion.\n")
	if !followed {
		fmt.Fprintf(out, "The server takes the stored definitions at its next start; to make it follow them now, run the import again with -endpoint <address of the server>.\n")
	}
	fmt.Fprintf(out, "A secret the source refers to is put in with praxium secret put. Then start the first run and read how it went (the address and the token are yours; the first run of a new source needs accept first_apply, and a start needs an Idempotency-Key of 8 to 128 characters that you choose, the same for a retry of the same start):\n"+
		"  curl -sS -X POST \"$BASE/v1/sync-runs\" -H \"Authorization: Bearer $TOKEN\" -H \"Content-Type: application/json\" \\\n"+
		"    -H \"Idempotency-Key: %s-first-run-0001\" \\\n"+
		"    -d '{\"kg\":\"main\",\"source_id\":%q,\"accept\":[\"first_apply\"]}'\n"+
		"  curl -sS -H \"Authorization: Bearer $TOKEN\" \"$BASE/v1/sync-runs/<the id it answers with, such as R-000007>\"\n", sourceID, sourceID)
}
