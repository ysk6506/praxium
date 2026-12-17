package httpsource

import (
	"strings"
	"testing"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

// [REQ-1801]
// The ways a source can fail are told apart in the cause of the run (ADR-0250): a refused connection, a name that has no address, a certificate, a time limit,
// a status (with its number), a refusal of the credentials, an answer that is not JSON. The cause holds the host and the port that were reached and no
// query, and the fixed reason every reader sees holds none of them.
func TestWroEachWayASourceFailsHasItsOwnSubCodeAndTheCauseNamesWhereItWent(t *testing.T) {
	cases := []struct {
		name   string
		reply  hsReply
		sub    string
		status int
		kind   string
	}{
		{"a refused connection", hsReply{hsErr: &egress.Error{Kind: egress.KindConnect, Reason: "the connection failed or broke", Refused: true}}, ingest.SubConnectRefused, 0, ingest.SrcConnectionLost},
		{"a connection that broke", hsReply{hsErr: &egress.Error{Kind: egress.KindConnect, Reason: "the connection failed or broke"}}, ingest.SubConnectFailed, 0, ingest.SrcConnectionLost},
		{"a name with no address", hsReply{hsErr: &egress.Error{Kind: egress.KindResolve, Reason: "the name did not resolve"}}, ingest.SubDNS, 0, ingest.SrcNameNotFound},
		{"a certificate", hsReply{hsErr: egress.Sanitize(hsUnknownAuthority())}, ingest.SubTLS, 0, ingest.SrcTLSRejected},
		{"a time limit", hsReply{hsErr: &egress.Error{Kind: egress.KindTimeout, Reason: "the time limit ran out"}}, ingest.SubTimeout, 0, ingest.SrcTimeout},
		{"a policy", hsReply{hsErr: &egress.Error{Kind: egress.KindPolicy, Reason: "the address is not allowed by the policy"}}, ingest.SubPolicyDenied, 0, ingest.SrcPolicyDenied},
		{"a status", hsStatus(404), ingest.SubHTTPStatus, 404, ingest.SrcRequestRejected},
		{"a source that fails", hsStatus(500), ingest.SubHTTPStatus, 500, ingest.SrcSourceBusy},
		{"credentials that are refused", hsStatus(401), ingest.SubAuthRejected, 401, ingest.SrcAuthFailed},
		{"an account that may not read", hsStatus(403), ingest.SubAuthRejected, 403, ingest.SrcAuthFailed},
		{"an answer that is not JSON", hsReply{hsStatus: 200, hsHeader: map[string][]string{"Content-Type": {"text/html"}}, hsBody: "<html>"}, ingest.SubResponseFormat, 0, ingest.SrcResponseFormat},
	}
	for _, c := range cases {
		g := hsNew(t, hsDoc("", "", "", ""), func(_ int, _ hsRequest) hsReply { return c.reply })
		_, err := g.hsRead(ingest.PageOptions{})
		se, ok := ingest.SourceErrorOf(err)
		if !ok || se.Sub != c.sub || se.Status != c.status || se.Kind != c.kind {
			t.Errorf("%s: %+v (%v)", c.name, se, err)
			continue
		}
		if !strings.HasPrefix(se.Target, "api.example.test:") {
			t.Errorf("%s: the target is %q", c.name, se.Target)
		}
		text := ingest.CauseText(err)
		if !strings.Contains(text, c.sub) || !strings.Contains(text, se.Target) || strings.Contains(text, "?") || strings.Contains(text, "status=active") {
			t.Errorf("%s: the cause is %q", c.name, text)
		}
		if c.status != 0 && !strings.Contains(text, "status "+itoa(c.status)) {
			t.Errorf("%s: the cause lacks the status: %q", c.name, text)
		}
		if reason := ingest.RunErrorReason(err); strings.Contains(reason, se.Target) || strings.Contains(reason, c.sub) {
			t.Errorf("%s: the fixed reason holds the finer cause: %q", c.name, reason)
		}
	}
}

// [REQ-1801]
// A record or an answer larger than the limit is told as too_large, apart from the answers that are not the shape the definition expects.
func TestWroAnAnswerLargerThanTheLimitIsTooLarge(t *testing.T) {
	g := hsNew(t, hsDoc("", "", "", `,"max_response_bytes":1024`), func(_ int, _ hsRequest) hsReply {
		return hsJSON(`{"items":[` + strings.Repeat(`{"serial":"S-0001","location":{"rack":"R1"}},`, 100) + `{"serial":"S-9","location":{"rack":"R1"}}]}`)
	})
	_, err := g.hsRead(ingest.PageOptions{})
	if se, ok := ingest.SourceErrorOf(err); !ok || se.Sub != ingest.SubTooLarge || se.Kind != ingest.SrcResponseFormat {
		t.Fatalf("%v", err)
	}
}
