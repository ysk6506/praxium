package main

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/definitions"
)

// auditTape keeps what the definitions service tells its auditor.
type auditTape struct {
	mu      sync.Mutex
	changes []definitions.ChangeRecord
	exports []definitions.ExportRecord
}

func (a *auditTape) Changed(_ context.Context, r definitions.ChangeRecord) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.changes = append(a.changes, r)
}

func (a *auditTape) Exported(_ context.Context, r definitions.ExportRecord) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.exports = append(a.exports, r)
}

// [REQ-164] [REQ-1680] [REQ-1681]
// The command line changes the definitions through the same service, so an apply and a revert are told to the auditor with who ran the command, and an
// export is told with the items it handed out and no content.
func TestAudTheCommandLineApplyRevertAndExportAreAudited(t *testing.T) {
	d := modelWiring(t)
	tape := &auditTape{}
	d.audit = tape
	dir, _ := appliedFolder(t, d)
	if len(tape.changes) != 1 || tape.changes[0].SetNo != 1 || !strings.HasPrefix(tape.changes[0].Actor.ID, "cli") || len(tape.changes[0].Items) == 0 {
		t.Fatalf("the first apply: %+v", tape.changes)
	}
	changed := strings.Replace(orgModel, "introduced_year", "founded_year", 1)
	if code, out, errOut := modelCmd(t, d, "apply", "-file", writeModelFile(t, changed), "-data-dir", dir, "-m", "second"); code != exitOK {
		t.Fatalf("second apply: %d %s%s", code, out, errOut)
	}
	if len(tape.changes) != 2 || tape.changes[1].SetNo != 2 || tape.changes[1].ParentSetNo != 1 {
		t.Fatalf("the second apply: %+v", tape.changes)
	}
	if code, out, errOut := defCmd(t, d, "revert", "-to", "1", "-data-dir", dir); code != exitOK {
		t.Fatalf("revert: %d %s%s", code, out, errOut)
	}
	if got := tape.changes[len(tape.changes)-1]; got.SetNo != 3 || got.Origin != definitions.OriginRestore {
		t.Fatalf("the revert: %+v", got)
	}
	if code, _, errOut := modelCmd(t, d, "export", "-data-dir", dir); code != exitOK {
		t.Fatalf("export: %d %s", code, errOut)
	}
	if len(tape.exports) != 1 || tape.exports[0].SetNo != 3 || len(tape.exports[0].Items) == 0 || !strings.HasPrefix(tape.exports[0].Actor.ID, "cli") {
		t.Fatalf("the export: %+v", tape.exports)
	}
}

// defCmd runs `praxium definitions ...` in this process.
func defCmd(t *testing.T, d wiring, args ...string) (code int, out, errOut string) {
	t.Helper()
	var stdout, stderr strings.Builder
	code = execute(append([]string{"definitions"}, args...), &stdout, &stderr, d)
	return code, stdout.String(), stderr.String()
}
