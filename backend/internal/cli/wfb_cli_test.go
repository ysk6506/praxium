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

// The commands of ADR-0256 call the routes of the same name: what they send, and what they print of a secret and of a masked value.

type wfbSeen struct {
	method, path, ifMatch, key string
	body                       map[string]any
}

func wfbFake(t *testing.T) (*httptest.Server, *[]wfbSeen) {
	t.Helper()
	var got []wfbSeen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		seen := wfbSeen{method: r.Method, path: r.URL.Path, ifMatch: r.Header.Get("If-Match"), key: r.Header.Get("Idempotency-Key")}
		_ = json.Unmarshal(raw, &seen.body)
		got = append(got, seen)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/users/ada", r.Method == "GET" && r.URL.Path == "/v1/sources/crm/webhook-keys/alerts":
			fmt.Fprint(w, `{"data":{"id":"ada","webhook_id":"alerts","roles":["viewer"],"etag":"\"tag-1\""},"meta":{}}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/field-masks"):
			fmt.Fprint(w, `{"data":[{"name":"hostname","position":1,"sensitivity":"open","masked":false,"reason":null},{"name":"owner","position":2,"sensitivity":"confidential","masked":true,"reason":"sensitivity_above_limit"}],"meta":{"result_complete":{"next_cursor":null}}}`)
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/raw-records"):
			fmt.Fprint(w, `{"data":[{"key":"SV1","fate":"used","declaration":"current","content":"present","fields":[{"name":"hostname","masked":false,"value":"web-01","reason":null},{"name":"owner","masked":true,"value":null,"reason":"sensitivity_above_limit"}]}],"meta":{"result_complete":{"next_cursor":null}}}`)
		case r.Method == "GET":
			fmt.Fprint(w, `{"data":[{"webhook_id":"alerts","kind":"alert","proof":"hmac","state":"not_issued"}],"meta":{"result_complete":{"next_cursor":null}}}`)
		case strings.HasSuffix(r.URL.Path, ":rotate-token") || strings.HasSuffix(r.URL.Path, "/webhook-keys") || strings.HasSuffix(r.URL.Path, ":rotate"):
			w.WriteHeader(201)
			fmt.Fprint(w, `{"data":{"id":"pxm_new","secret":"wfb-secret-not-real","token":"pxm_new_wfb-secret-not-real"},"meta":{}}`)
		default:
			fmt.Fprint(w, `{"data":{"id":"ada","state":"active"},"meta":{}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func wfbRun(srv *httptest.Server, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	all := append([]string{"--endpoint", srv.URL, "--token", "wfb-test-token-not-real"}, args...)
	code := cli.Run(all, fixedEnv(nil, nil), &stdout, &stderr, nil)
	return code, stdout.String(), stderr.String()
}

// [REQ-1924]
func TestWfbTheUserCommandsReadTheTagAndSendTheRolesWithTheReason(t *testing.T) {
	srv, got := wfbFake(t)
	if code, out, errOut := wfbRun(srv, "admin", "user", "set-roles", "ada", "--role", "viewer", "--role", "editor", "--reason", "joins the team"); code != cli.ExitOK {
		t.Fatalf("set-roles: %d %q %q", code, out, errOut)
	}
	if len(*got) != 2 || (*got)[0].method != "GET" || (*got)[1].method != "PATCH" || (*got)[1].path != "/v1/users/ada" || (*got)[1].ifMatch != `"tag-1"` || (*got)[1].key == "" {
		t.Fatalf("a read for the tag, then a change by it: %+v", *got)
	}
	roles, _ := (*got)[1].body["roles"].([]any)
	if len(roles) != 2 || (*got)[1].body["reason"] != "joins the team" {
		t.Fatalf("the body: %v", (*got)[1].body)
	}
	if code, _, errOut := wfbRun(srv, "admin", "user", "set-roles", "ada", "--role", "viewer"); code != cli.ExitUsage || !strings.Contains(errOut, "--reason") {
		t.Fatalf("no reason: %d %q", code, errOut)
	}
	*got = nil
	if code, _, _ := wfbRun(srv, "admin", "user", "enable", "ada"); code != cli.ExitOK || (*got)[0].path != "/v1/users/ada:enable" || (*got)[0].method != "POST" {
		t.Fatalf("enable: %+v", *got)
	}
	if code, out, _ := wfbRun(srv, "admin", "user", "show", "ada"); code != cli.ExitOK || !strings.Contains(out, "ada") {
		t.Fatalf("show: %d %q", code, out)
	}
}

// [REQ-1913]
func TestWfbRotatingATokenSendsTheGraceAndShowsTheNewSecretOnce(t *testing.T) {
	srv, got := wfbFake(t)
	code, out, _ := wfbRun(srv, "admin", "account", "rotate-token", "feed", "--token-id", "pxm_old", "--grace-seconds", "600")
	if code != cli.ExitOK || !strings.Contains(out, "wfb-secret-not-real") || !strings.Contains(out, "only time") {
		t.Fatalf("rotate: %d %q", code, out)
	}
	if g := (*got)[0]; g.path != "/v1/system-accounts/feed:rotate-token" || g.body["token_id"] != "pxm_old" || g.body["grace_seconds"] != float64(600) || g.key == "" {
		t.Fatalf("what was sent: %+v", g)
	}
	*got = nil
	if code, _, _ := wfbRun(srv, "admin", "account", "rotate-token", "feed", "--token-id", "pxm_old"); code != cli.ExitOK {
		t.Fatal("without a grace")
	}
	if _, has := (*got)[0].body["grace_seconds"]; has {
		t.Errorf("a grace that was not given is left to the server's default: %v", (*got)[0].body)
	}
	if code, _, errOut := wfbRun(srv, "admin", "account", "rotate-token", "feed"); code != cli.ExitUsage || !strings.Contains(errOut, "--token-id") {
		t.Fatalf("no token: %d %q", code, errOut)
	}
}

// [REQ-1918]
func TestWfbTheWebhookKeyCommandsCallTheRoutesUnderTheSource(t *testing.T) {
	srv, got := wfbFake(t)
	for _, c := range []struct {
		args         []string
		method, path string
	}{
		{[]string{"issue", "crm", "alerts"}, "POST", "/v1/sources/crm/webhook-keys"},
		{[]string{"rotate", "crm", "alerts"}, "POST", "/v1/sources/crm/webhook-keys/alerts:rotate"},
		{[]string{"retire", "crm", "alerts", "--version", "1"}, "POST", "/v1/sources/crm/webhook-keys/alerts/versions/1:retire"},
	} {
		*got = nil
		if code, out, errOut := wfbRun(srv, append([]string{"admin", "webhook-key"}, c.args...)...); code != cli.ExitOK {
			t.Fatalf("%v: %d %q %q", c.args, code, out, errOut)
		}
		if g := (*got)[0]; g.method != c.method || g.path != c.path || g.key == "" {
			t.Errorf("%v: %+v", c.args, g)
		}
	}
	*got = nil
	if code, _, _ := wfbRun(srv, "admin", "webhook-key", "revoke", "crm", "alerts"); code != cli.ExitOK || len(*got) != 2 || (*got)[1].method != "DELETE" || (*got)[1].ifMatch != `"tag-1"` {
		t.Fatalf("revoke reads the tag and deletes by it: %+v", *got)
	}
	if code, out, _ := wfbRun(srv, "admin", "webhook-key", "list", "crm"); code != cli.ExitOK || !strings.Contains(out, "not_issued") {
		t.Fatalf("list: %d %q", code, out)
	}
	if code, _, errOut := wfbRun(srv, "admin", "webhook-key", "retire", "crm", "alerts"); code != cli.ExitUsage || !strings.Contains(errOut, "--version") {
		t.Fatalf("retire without a version: %d %q", code, errOut)
	}
}

// [REQ-1920] [REQ-1921]
func TestWfbRawRecordsAreShownWithTheMaskedValuesAsTheirReasons(t *testing.T) {
	srv, got := wfbFake(t)
	code, out, _ := wfbRun(srv, "kg", "raw-records", "crm", "servers")
	if code != cli.ExitOK || !strings.Contains(out, "hostname=web-01") || !strings.Contains(out, "owner=(sensitivity_above_limit)") || (*got)[0].path != "/v1/kgs/main/sources/crm/datasets/servers/raw-records" {
		t.Fatalf("raw-records: %d %q %+v", code, out, *got)
	}
	if code, out, _ := wfbRun(srv, "kg", "raw-records", "crm", "servers", "--masks", "--kg", "other"); code != cli.ExitOK || !strings.Contains(out, "sensitivity_above_limit") ||
		(*got)[len(*got)-1].path != "/v1/kgs/other/sources/crm/datasets/servers/field-masks" {
		t.Fatalf("masks: %d %q", code, out)
	}
}
