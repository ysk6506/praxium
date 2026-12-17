package cli_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/cli"
)

// The tests of kg definitions accept (ADR-0164). Every helper here starts with dgr and declares no method. The KGs and the hashes are made
// up.

// dgrAcceptAnswer is what the fake server answers to an acceptance of KG kg asked with the body.
func dgrAcceptAnswer(kg, body string) (int, string) {
	if kg == "busy" {
		return http.StatusConflict, `{"error":{"code":"conflict.state_not_allowed","status":409,"title":"Conflict","params":{"resource":"kg","id":"busy","reason":"lease_held"},"trace_id":"tr-1"}}`
	}
	side := `{"definition_set_no":3,"definition_set_hash":"` + strings.Repeat("a", 64) + `","model_hash":"` + strings.Repeat("b", 64) + `","standard_model_hash":%s}`
	from, to := fmt.Sprintf(side, `"`+strings.Repeat("c", 64)+`"`), fmt.Sprintf(side, "null")
	leaving := `[{"type_no":45,"object_type":"PhysicalServer","attribute_nos":[240,241],"whole_type":false,"objects":12,"estimated":false},` +
		`{"type_no":900,"object_type":null,"attribute_nos":[901],"whole_type":true,"objects":3000,"estimated":true}]`
	outcome, seq, dry := "accepted", "41", "false"
	switch {
	case kg == "odd":
		return http.StatusOK, `{"data":[1],"meta":{}}`
	case kg == "same":
		outcome, seq, leaving = "nothing_to_do", "null", "[]"
	case kg == "bare":
		outcome, seq, dry, leaving = "would_accept", "null", "true", "[]"
	case strings.Contains(body, `"dry_run":true`):
		outcome, seq, dry = "would_accept", "null", "true"
	}
	return http.StatusOK, `{"data":{"kg":"kg-000000000000000` + fmt.Sprint(len(kg)) + `","dry_run":` + dry + `,"outcome":"` + outcome + `","from":` + from +
		`,"to":` + to + `,"from_change_seq":` + seq + `,"leaving":` + leaving + `},"meta":{"trace_id":"tr-1"}}`
}

// dgrAccepting runs kg definitions accept with the words against a fake server, and gives the exit code, the output, the request it
// sent (method, path, body, whether it had an Idempotency-Key) and the error output.
func dgrAccepting(t *testing.T, words ...string) (int, string, string, string) {
	t.Helper()
	var asked string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		asked = fmt.Sprintf("%s %s %s %t", r.Method, r.URL.Path, body, r.Header.Get("Idempotency-Key") != "")
		kg := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/kgs/"), "/definitions:accept")
		status, answer := dgrAcceptAnswer(kg, string(body))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		fmt.Fprint(w, answer)
	}))
	t.Cleanup(srv.Close)
	var out, errOut bytes.Buffer
	code := cli.Run(append([]string{"--endpoint", srv.URL, "--token", "dgr-test-token-not-real"}, words...), fixedEnv(nil, nil), &out, &errOut, nil)
	return code, out.String(), asked, errOut.String()
}

// [REQ-813]
// kg definitions accept asks the route of the KG (main by default) with the dry run it was given and a key, and says what the server found
// and did: the two sides, what leaves the rows of now and what comes next; --json prints the data. A refusal ends with the code of a
// conflict, and a word the command does not take is a usage error that sends nothing.
func TestDgrKgDefinitionsAcceptAsksTheRouteAndSaysWhatComesNext(t *testing.T) {
	code, out, asked, _ := dgrAccepting(t, "kg", "definitions", "accept", "--dry-run")
	if code != 0 || asked != `POST /v1/kgs/main/definitions:accept {"dry_run":true} true` {
		t.Fatalf("the dry run: %d %q", code, asked)
	}
	for _, want := range []string{"dry run, nothing written", "D-3 (model bbbbbbbbbbbb, standard model cccccccccccc)", "PhysicalServer (type 45): attributes 240, 241; 12 objects",
		"type 900: the whole type, which the server's model has not; about 3000 objects", "without -dry-run"} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run does not say %q:\n%s", want, out)
		}
	}
	code, out, asked, _ = dgrAccepting(t, "kg", "definitions", "accept", "-kg", "other")
	if code != 0 || asked != `POST /v1/kgs/other/definitions:accept {"dry_run":false} true` || !strings.Contains(out, "from change 41") ||
		!strings.Contains(out, "definitions_changed") || !strings.Contains(out, "praxium definitions revert") {
		t.Fatalf("the acceptance: %d %q\n%s", code, asked, out)
	}
	if code, out, _, _ = dgrAccepting(t, "kg", "definitions", "accept", "--kg", "same"); code != 0 || !strings.Contains(out, "nothing to do") ||
		strings.Contains(out, "leaves") {
		t.Fatalf("nothing to do: %d\n%s", code, out)
	}
	code, out, _, _ = dgrAccepting(t, "--json", "kg", "definitions", "accept", "--dry-run")
	var data map[string]any
	if err := json.Unmarshal([]byte(out), &data); code != 0 || err != nil || data["outcome"] != "would_accept" {
		t.Fatalf("--json: %d %v\n%s", code, err, out)
	}
	if code, out, _, _ = dgrAccepting(t, "kg", "definitions", "accept", "--kg", "bare", "--dry-run"); code != 0 || !strings.Contains(out, "no value leaves") {
		t.Fatalf("a dry run with nothing that leaves: %d\n%s", code, out)
	}
	if code, _, _, _ := dgrAccepting(t, "kg", "definitions", "accept", "--kg", "odd"); code != cli.ExitTransport {
		t.Fatalf("an answer that is not an acceptance: %d", code)
	}
	if code, _, _, errOut := dgrAccepting(t, "kg", "definitions", "accept", "--kg", "busy"); code != cli.ExitConflict || !strings.Contains(errOut, "state_not_allowed") {
		t.Fatalf("a refusal: %d %s", code, errOut)
	}
	for _, words := range [][]string{{"kg", "definitions"}, {"kg", "definitions", "take"}, {"kg", "definitions", "accept", "main"}, {"kg", "definitions", "accept", "--bogus"}} {
		if code, _, asked, _ := dgrAccepting(t, words...); code != cli.ExitUsage || asked != "" {
			t.Errorf("%v: %d %q", words, code, asked)
		}
	}
	if help, ok := cli.Help([]string{"kg", "definitions", "accept"}); !ok || !strings.Contains(help, "--dry-run") || !strings.Contains(help, "backup") {
		t.Errorf("the help: %v %s", ok, help)
	}
}
