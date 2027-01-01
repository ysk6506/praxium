package httpapi_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
)

// brokenAudit is an audit record that cannot be written.
type brokenAudit struct{ access.AuditLog }

func (brokenAudit) Append(context.Context, access.AuditEntry) error {
	return errors.New("the audit table is not there")
}

// [REQ-1682]
// A line that cannot be written is an error in the log of the server, and the auditor does not fail the change for it; a process with no
// audit record writes the change as a log line with audit set to true, with names and counts and no name of a field.
func TestAudAFailedAuditWriteIsLoggedAndACommandWritesALogLine(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	change := definitions.ChangeRecord{At: irStart, Actor: definitions.Actor{ID: "cli-ada"}, SetNo: 2, Origin: definitions.OriginChange,
		Items: []definitions.ItemChange{{ItemID: "item-1", Kind: "source", Name: "src_a", Op: definitions.OpChanged, Revision: 2, Keys: []string{"connection.port"}}}}

	httpapi.DefinitionsAuditor{Log: brokenAudit{}, Logger: logger}.Changed(context.Background(), change)
	for _, want := range []string{"level=ERROR", "the audit record could not be written", access.ActionDefinitionChanged} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the line lacks %q: %s", want, out.String())
		}
	}

	out.Reset()
	httpapi.LogDefinitionsAuditor{Logger: logger}.Changed(context.Background(), change)
	for _, want := range []string{"audit=true", "actor=cli-ada", "set_no=2", "items=1"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the line lacks %q: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "connection.port") {
		t.Errorf("the log line names fields: %s", out.String())
	}
}
