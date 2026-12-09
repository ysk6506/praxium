package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/falkorsink"
)

// The document of the shape of the graph (docs/design-docs/falkordb-graph-schema.md) says the schema version the code writes into the meta node of the
// graph, so a change of the version cannot go without the document.
//
// [REQ-1177]
func TestFalkorSchemaDocumentSaysTheSchemaVersionOfTheCode(t *testing.T) {
	doc, err := os.ReadFile("../../../docs/design-docs/falkordb-graph-schema.md")
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("스키마 버전: %d", falkorsink.SchemaVersion)
	if !strings.Contains(string(doc), want) {
		t.Fatalf("the document of the schema does not say the schema version of the code (%s)", want)
	}
}
