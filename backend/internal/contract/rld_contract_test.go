package contract

import (
	"strconv"
	"strings"
	"testing"
)

// The test of the routes of the definitions a server holds in the contract the program embeds (ADR-0162). It adds no helper.

// [REQ-796] [REQ-797]
// The embedded contract has the status of the definitions a server holds for readers and their reload for operators, and says so in the
// summary of the document, which counts every operation; a document that cannot be read is said as one.
func TestRldTheContractHasTheStatusAndTheReloadOfTheDefinitions(t *testing.T) {
	doc, err := ParseDocument(OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, op := range doc.Operations() {
		roles[op.Method+" "+op.Path] = strings.Join(op.Roles, ",")
	}
	if roles["GET /v1/definitions-status"] != "read" || roles["POST /v1/definitions:reload"] != "operator" {
		t.Errorf("the routes of the definitions held: %q %q", roles["GET /v1/definitions-status"], roles["POST /v1/definitions:reload"])
	}
	if got := Describe(OpenAPI()); !strings.HasSuffix(got, ": "+strconv.Itoa(len(doc.Operations()))+" operations") {
		t.Errorf("the summary of the document: %s", got)
	}
	if got := Describe([]byte("not a contract")); got != "unreadable contract" {
		t.Errorf("the summary of a document that cannot be read: %s", got)
	}
}
