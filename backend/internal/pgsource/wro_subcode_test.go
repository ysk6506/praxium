package pgsource

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/lib/pq"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/ingest"
)

const (
	wroHost = "db.example.test"
	wroPort = 5432
)

func wroWhere(err error) *ingest.SourceError {
	se, _ := ingest.SourceErrorOf(atTarget(classify(context.Background(), err), wroHost, wroPort))
	return se
}

// [REQ-1801] [REQ-1813]
// Every failure of a connection the adapter can tell says its sub-code and where the connection went (host:port of the definition), and the cause that a run
// keeps says no more of the connection than that: no user, no password, no database and no parameter of the connection.
func TestWroEveryFailureOfAConnectionSaysWhereItWent(t *testing.T) {
	wrapped := func(ee *egress.Error) error {
		return errors.Join(errors.New("dial postgres://dbuser:pa55w0rd-example@"+wroHost+":5432/inventory?sslmode=disable"), ee)
	}
	cases := []struct {
		name string
		err  error
		kind string
		sub  string
	}{
		{"refused", wrapped(&egress.Error{Kind: egress.KindConnect, Refused: true}), ingest.SrcConnectionLost, ingest.SubConnectRefused},
		{"broke", wrapped(&egress.Error{Kind: egress.KindConnect}), ingest.SrcConnectionLost, ingest.SubConnectFailed},
		{"no address", wrapped(&egress.Error{Kind: egress.KindResolve}), ingest.SrcNameNotFound, ingest.SubDNS},
		{"policy", wrapped(&egress.Error{Kind: egress.KindPolicy, Reason: "address not allowed"}), ingest.SrcPolicyDenied, ingest.SubPolicyDenied},
		{"certificate", wrapped(&egress.Error{Kind: egress.KindTLS}), ingest.SrcTLSRejected, ingest.SubTLS},
		{"pinned key", errors.Join(wrapped(&egress.Error{Kind: egress.KindTLS}), &egress.PinMismatchError{Presented: "sha256/example"}), ingest.SrcTLSRejected, ingest.SubTLS},
		{"no TLS offered", pq.ErrSSLNotSupported, ingest.SrcTLSRejected, ingest.SubTLS},
		{"slow connection", wrapped(&egress.Error{Kind: egress.KindTimeout}), ingest.SrcTimeout, ingest.SubTimeout},
		{"deadline", context.DeadlineExceeded, ingest.SrcTimeout, ingest.SubTimeout},
		{"statement time", &pq.Error{Code: "57014", Message: "canceling statement due to statement timeout"}, ingest.SrcTimeout, ingest.SubTimeout},
		{"wrong password", &pq.Error{Code: "28P01", Message: "password authentication failed for user \"dbuser\""}, ingest.SrcAuthFailed, ingest.SubAuthRejected},
		{"no such role", &pq.Error{Code: "28000", Message: "role \"nobody\" does not exist"}, ingest.SrcAuthFailed, ingest.SubAuthRejected},
		{"no right", &pq.Error{Code: "42501", Message: "permission denied for table servers"}, ingest.SrcAuthFailed, ingest.SubAuthRejected},
		{"shut down", &pq.Error{Code: "57P01", Message: "terminating connection due to administrator command"}, ingest.SrcConnectionLost, ingest.SubConnectFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			se := wroWhere(c.err)
			if se == nil || se.Kind != c.kind || se.Sub != c.sub || se.Target != wroHost+":5432" {
				t.Fatalf("the error is %+v, want %s %s at %s:5432", se, c.kind, c.sub, wroHost)
			}
			text := ingest.CauseText(se)
			if !strings.Contains(text, "("+c.sub+", "+wroHost+":5432") {
				t.Errorf("the cause does not say where: %q", text)
			}
			for _, leak := range []string{"dbuser", "pa55w0rd", "inventory", "sslmode=", "nobody", "postgres://", "servers"} {
				if strings.Contains(text, leak) {
					t.Errorf("the cause holds %q: %q", leak, text)
				}
			}
		})
	}
}

// [REQ-1813]
// An address with a colon (IPv6) is put in brackets, and an error that is not told by a sub-code, or that has its target already, is given as it is.
func TestWroTheTargetOfAConnectionIsPutInOnlyOnce(t *testing.T) {
	se, _ := ingest.SourceErrorOf(atTarget(classify(context.Background(), &egress.Error{Kind: egress.KindConnect, Refused: true}), "2001:db8::7", 5433))
	if se == nil || se.Target != "[2001:db8::7]:5433" {
		t.Fatalf("an IPv6 target: %+v", se)
	}
	again, _ := ingest.SourceErrorOf(atTarget(se, wroHost, 1))
	if again.Target != "[2001:db8::7]:5433" {
		t.Errorf("a target given is replaced: %q", again.Target)
	}
	plain := sourceErr(ingest.SrcRequestRejected, "the source has no database of that name", nil)
	if got, _ := ingest.SourceErrorOf(atTarget(plain, wroHost, wroPort)); got.Target != "" {
		t.Errorf("an error with no sub-code was given a target: %q", got.Target)
	}
	if err := errors.New("not a source error"); atTarget(err, wroHost, wroPort) != err {
		t.Error("an error of another kind was changed")
	}
}

// [REQ-1813]
// Against a real server: a port nobody listens at and a wrong password each say their sub-code and where the connection went, and the cause holds no password.
func TestWroARealServerThatRefusesOrDoesNotAcceptTheLoginIsToldWhereItIs(t *testing.T) {
	r := pgsNewRig(t)
	r.exec(`CREATE TABLE t (k int primary key)`)

	r.addSecret("sec_wrong", r.user, "wrong-password-for-tests")
	r.secretID = "sec_wrong"
	se := pgsSrcErr(t, r.read(pgsOneDS(), ingest.PageOptions{}).err, ingest.SrcAuthFailed)
	want := r.host + ":" + strconv.Itoa(r.port)
	if se.Sub != ingest.SubAuthRejected || se.Target != want {
		t.Errorf("a wrong password: %q at %q, want %q at %q", se.Sub, se.Target, ingest.SubAuthRejected, want)
	}
	if text := ingest.CauseText(se); strings.Contains(text, "wrong-password-for-tests") || !strings.Contains(text, "(auth_rejected, "+want+")") {
		t.Errorf("the cause of a wrong password: %q", text)
	}

	r.addSecretAt("sec_closed", r.user, r.pass, 1)
	r.secretID, r.docPort = "sec_closed", 1
	se = pgsSrcErr(t, r.read(pgsOneDS(), ingest.PageOptions{}).err, ingest.SrcConnectionLost)
	if se.Sub != ingest.SubConnectRefused || se.Target != r.host+":1" {
		t.Errorf("a port nobody listens at: %q at %q", se.Sub, se.Target)
	}
}
