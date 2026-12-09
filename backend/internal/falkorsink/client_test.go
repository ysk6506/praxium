package falkorsink

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

func code(err error) kernel.Code { return kernel.CodeOf(err) }

// The client sends GRAPH.QUERY with the parameters written as the literals of Cypher in front of the query, logs in with the user and the
// password, and the server's error replies come back as errors of a code.
//
// [REQ-461]
func TestClientLogsInSendsParametersAndNamesTheErrorsOfTheServer(t *testing.T) {
	f := NewFake(t, "praxium", "s3cret-pw")
	c, err := Dial(context.Background(), Config{Addr: f.Addr(), User: "praxium", Password: "s3cret-pw"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Query(context.Background(), "g", "UNWIND $rows AS r MERGE (n:`Site` {praxium_id: r.id}) SET n = r.props",
		map[string]any{"rows": []any{map[string]any{"id": "obj_1", "props": map[string]any{"praxium_id": "obj_1", "n": int64(3)}}}}); err != nil {
		t.Fatal(err)
	}
	if got := f.Nodes("g")["obj_1"]; got.Label != "Site" || got.Props["n"] != int64(3) {
		t.Fatalf("the node is %+v", got)
	}
	err = c.Query(context.Background(), "g", "MATCH (n) RETURN n", nil)
	if code(err) != CodeQuery || !strings.Contains(err.Error(), "does not know this query") {
		t.Fatalf("an error reply of the server must be %s with its text, got %v", CodeQuery, err)
	}
	if err := c.DeleteGraph(context.Background(), "nothing-here"); err != nil {
		t.Fatalf("deleting a graph that is not there is no error: %v", err)
	}
	if got := strings.Join(f.Log(), "\n"); strings.Contains(got, "s3cret-pw") {
		t.Fatalf("the log of the server holds the password:\n%s", got)
	}
}

// A wrong password is falkordb_auth_failed, and the password is in no error, no text of the configuration and no formatted value.
//
// [REQ-461]
func TestClientNeverWritesThePassword(t *testing.T) {
	f := NewFake(t, "", "right-password-1")
	cfg := Config{Addr: f.Addr(), Password: "wrong-password-2"}
	_, err := Dial(context.Background(), cfg)
	if code(err) != CodeAuth {
		t.Fatalf("want %s, got %v", CodeAuth, err)
	}
	texts := []string{err.Error(), cfg.String(), cfg.GoString(), fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, cfg)}
	_, err = Dial(context.Background(), Config{Addr: f.Addr()}) // no password: the server asks for it at the first command
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range texts {
		if strings.Contains(s, "wrong-password-2") || strings.Contains(s, "right-password-1") {
			t.Fatalf("a password is in %q", s)
		}
	}
	if err := Test(context.Background(), Config{Addr: f.Addr()}); code(err) != CodeQuery || strings.Contains(err.Error(), "password-") {
		t.Fatalf("a server that wants a password and gets none answers with an error reply: %v", err)
	}
}

// A server that does not answer ends the command by the time limit, and a name or an address that no store is at is refused.
//
// [REQ-461]
func TestClientEndsASilentServerAndRefusesAddressesNoStoreIsAt(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go serveSilence(ln)
	c, err := Dial(context.Background(), Config{Addr: ln.Addr().String(), Timeout: 150 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Do(context.Background(), "PING"); code(err) != CodeTimeout {
		t.Fatalf("want %s, got %v", CodeTimeout, err)
	}
	for _, addr := range []string{"169.254.169.254:6379", "0.0.0.0:6379", "[fe80::1]:6379", "224.0.0.1:6379"} {
		if _, err := Dial(context.Background(), Config{Addr: addr}); code(err) != CodeConfig {
			t.Errorf("%s: want %s, got %v", addr, CodeConfig, err)
		}
	}
	for _, addr := range []string{"", "no-port", ":6379", "host:"} {
		if err := (Config{Addr: addr}).Check(); code(err) != CodeConfig {
			t.Errorf("%q: want %s, got %v", addr, CodeConfig, err)
		}
	}
	if _, err := Dial(context.Background(), Config{Addr: "127.0.0.1:1", Timeout: time.Second}); code(err) != CodeUnreachable {
		t.Fatalf("a closed port is %s: %v", CodeUnreachable, err)
	}
}

// TLS checks the certificate: the one of the authority that is given is trusted and another is falkordb_tls_failed; there is no way to skip
// the check.
//
// [REQ-461]
func TestClientSpeaksTLSAndChecksTheCertificate(t *testing.T) {
	f := NewFake(t, "", "")
	ca, cert := testCert(t)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go proxyTo(ln, f.Addr())
	if err := Test(context.Background(), Config{Addr: ln.Addr().String(), TLS: true, CAPEM: ca}); err != nil {
		t.Fatalf("the server of the authority given must be trusted: %v", err)
	}
	if err := Test(context.Background(), Config{Addr: ln.Addr().String(), TLS: true}); code(err) != CodeTLS {
		t.Fatalf("a certificate of an authority nobody trusts must be %s: %v", CodeTLS, err)
	}
	if err := Test(context.Background(), Config{Addr: ln.Addr().String(), TLS: true, CAPEM: []byte("not pem")}); code(err) != CodeConfig {
		t.Fatalf("a file without a certificate must be %s: %v", CodeConfig, err)
	}
}

func testCert(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()
	stream := &fixedStream{}
	key, err := ecdsa.GenerateKey(elliptic.P256(), stream)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "falkordb.example.test"}, NotBefore: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC), IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(stream, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// What comes from the KG goes through parameters, escaped: a text that tries to end its string and add to the query stays a value, and the
// names that go into the text of a query are checked.
//
// [REQ-462]
func TestValuesAreEscapedAndNamesAreChecked(t *testing.T) {
	f := NewFake(t, "", "")
	c, err := Dial(context.Background(), Config{Addr: f.Addr()})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	evil := "x\"}) DETACH DELETE n //\\ line\nbreak\ttab é한\x01 end"
	rows := []any{map[string]any{"id": "obj_1", "props": map[string]any{"praxium_id": "obj_1", "org.note": evil, "list": []any{"a", int64(2), true}, "none": nil}}}
	if err := c.Query(context.Background(), "g", "UNWIND $rows AS r MERGE (n:`Site` {praxium_id: r.id}) SET n = r.props", map[string]any{"rows": rows}); err != nil {
		t.Fatal(err)
	}
	got := f.Nodes("g")["obj_1"].Props
	if got["org.note"] != "x\"}) DETACH DELETE n //\\ line\nbreak\ttab é한\x01 end" || len(got["list"].([]any)) != 3 || got["none"] != nil {
		t.Fatalf("the value did not come through as it went: %#v", got)
	}
	for _, query := range f.Log() {
		if strings.Contains(query, "DETACH DELETE n //") && !strings.Contains(query, `\"}) DETACH`) {
			t.Fatalf("a quote of a value is not escaped in %q", query)
		}
	}
	for _, bad := range []string{"Site`) DETACH DELETE (n", "a b", "", "9Site"} {
		if _, err := quoteName(bad); code(err) != CodeModel {
			t.Errorf("%q must not be a label", bad)
		}
	}
	var b strings.Builder
	if err := writeLiteral(&b, map[string]any{"a`b": 1}); code(err) != CodeConfig {
		t.Errorf("a key with a backtick must be refused: %v", err)
	}
	if err := c.Query(context.Background(), "g", "RETURN 1", map[string]any{"Bad Name": 1}); code(err) != CodeConfig {
		t.Errorf("a bad name of a parameter must be refused: %v", err)
	}
}

// A reply that is not RESP is falkordb_protocol_error, and a reply that is too long is not read.
//
// [REQ-461]
func TestReplyThatIsNotRESPIsAProtocolError(t *testing.T) {
	for name, wire := range map[string]string{"junk": "hello\r\n", "bad length": "$99999999999\r\n", "no CRLF": "+OK\n"} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go answerOnce(ln, wire)
		c, err := Dial(context.Background(), Config{Addr: ln.Addr().String(), Timeout: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.Do(context.Background(), "PING")
		if code(err) != CodeProtocol && code(err) != CodeUnreachable {
			t.Errorf("%s: want %s, got %v", name, CodeProtocol, err)
		}
		_ = c.Close()
		_ = ln.Close()
	}
	if _, err := readReply(bufioReader(bytes.NewReader([]byte("*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n*1\r\n:1\r\n")))); err == nil {
		t.Fatal("a reply nested too deep must be refused")
	}
}

func bufioReader(r io.Reader) *bufio.Reader { return bufio.NewReader(r) }

// serveSilence takes connections and says nothing.
func serveSilence(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = io.Copy(io.Discard, c)
	}
}

// proxyTo hands every connection it takes to the plain server at addr.
func proxyTo(ln net.Listener, addr string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer func() { _ = c.Close() }()
			back, err := net.Dial("tcp", addr)
			if err != nil {
				return
			}
			defer func() { _ = back.Close() }()
			go func() { _, _ = io.Copy(back, c) }()
			_, _ = io.Copy(c, back)
		}()
	}
}

// answerOnce reads the first command of one connection and answers with the bytes given.
func answerOnce(ln net.Listener, wire string) {
	c, err := ln.Accept()
	if err != nil {
		return
	}
	buf := make([]byte, 256)
	_, _ = c.Read(buf)
	_, _ = c.Write([]byte(wire))
	time.Sleep(50 * time.Millisecond)
	_ = c.Close()
}

// fixedStream is the stream of bytes a test key is made from: the key lives for one test and protects nothing, and a test that reads no system
// entropy is the same on every run (REQ-001).
type fixedStream struct{ n uint64 }

func (s *fixedStream) Read(p []byte) (int, error) {
	for i := 0; i < len(p); {
		s.n++
		sum := sha256.Sum256([]byte("praxium falkorsink test stream " + strconv.FormatUint(s.n, 10)))
		i += copy(p[i:], sum[:])
	}
	return len(p), nil
}
