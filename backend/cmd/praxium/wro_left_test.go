package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1815]
// A run the command leaves where it is because it could not go on says why in the words of the one way a cause is written (the secrets taken out), like every
// other cause of a run (ADR-0238, ADR-0250): the error that stopped it may hold the address of a database with a password.
func TestWroTheMessageOfARunThatCouldNotGoOnHasNoSecretInIt(t *testing.T) {
	cause := errors.New("could not clean up: dial postgres://dbuser:pa55w0rd-example@db.example.test:5432/inventory failed")
	_, err := runOutcome(cliDone{no: 4, res: ingest.FlowResult{Left: ingest.LeftStuck}, err: cause})
	if err == nil {
		t.Fatal("a run that is left is no success")
	}
	text := errText(err)
	if !strings.Contains(text, "the run R-000004 is left where it is: it could not go on (") || !strings.Contains(text, "could not clean up") {
		t.Errorf("the message: %q", text)
	}
	if strings.Contains(text, "pa55w0rd-example") {
		t.Errorf("the message holds the password: %q", text)
	}
}
