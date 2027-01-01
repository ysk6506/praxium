package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1809]
// The guide that `ingest init` writes says that the reasons of unreadable lines are in the samples of the run report and not among the
// record problems, and why, and reads the cause of a failed run: every sub-code has a row with what it means and where to fix it.
func TestTheGuideSaysWhereTheReasonsOfUnreadableLinesAreAndHowToReadACause(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ex")
	if code, _, stderr := cmdRun(t, "ingest", "init", "-out", out); code != exitOK {
		t.Fatalf("init failed (%d): %s", code, stderr)
	}
	b, err := os.ReadFile(filepath.Join(out, "ingest-definitions.md"))
	if err != nil {
		t.Fatal(err)
	}
	guide := string(b)
	for _, want := range []string{"report.datasets[].samples", "`record-problems`에 없다", "문제 기록에 붙지 못하기 때문이다"} {
		if !strings.Contains(guide, want) {
			t.Errorf("the guide does not say %q", want)
		}
	}
	for _, code := range []string{ingest.SubConnectRefused, ingest.SubConnectFailed, ingest.SubDNS, ingest.SubTLS, ingest.SubTimeout,
		ingest.SubHTTPStatus, ingest.SubAuthRejected, ingest.SubResponseFormat, ingest.SubTooLarge, ingest.SubPolicyDenied,
		ingest.SubSecretNotFound, ingest.SubSecretRetired, ingest.SubSecretDenied} {
		row := regexp.MustCompile("(?m)^\\s*\\| `" + code + "` \\|[^|\n]*[^|\\s][^|\n]*\\|[^|\n]*[^|\\s][^|\n]*\\|\\s*$")
		if !row.MatchString(guide) {
			t.Errorf("the guide has no row that says what %s means and where to fix it", code)
		}
	}
}

// [REQ-1957]
// The guide that `ingest init` writes says that the numbers of the report from identify to isolate are of what the run looked at again and
// not totals of the KG, and where the numbers of the whole KG are read.
func TestTheGuideSaysTheNumbersOfAReportAreNotTotalsOfTheKG(t *testing.T) {
	out := filepath.Join(t.TempDir(), "ex")
	if code, _, stderr := cmdRun(t, "ingest", "init", "-out", out); code != exitOK {
		t.Fatalf("init failed (%d): %s", code, stderr)
	}
	b, err := os.ReadFile(filepath.Join(out, "ingest-definitions.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"KG 전체의 합이 아니라 이 실행이 다시 본 범위의 수다", "record-problems", "queries:quality", "/health"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the guide does not say %q", want)
		}
	}
}
