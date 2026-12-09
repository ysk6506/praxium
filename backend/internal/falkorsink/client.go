package falkorsink

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The codes of a failure of the sink. They are what a run report says when the copy did not go through (ADR-0172).
const (
	// CodeConfig is a setting of the connection that cannot be used.
	CodeConfig kernel.Code = "falkordb_config_invalid"
	// CodeUnreachable is a server that cannot be connected to, or that dropped the connection.
	CodeUnreachable kernel.Code = "falkordb_unreachable"
	// CodeTLS is a TLS handshake that did not succeed (the certificate is checked, never skipped).
	CodeTLS kernel.Code = "falkordb_tls_failed"
	// CodeAuth is a user or password the server did not accept.
	CodeAuth kernel.Code = "falkordb_auth_failed"
	// CodeTimeout is a server that did not answer in time.
	CodeTimeout kernel.Code = "falkordb_timeout"
	// CodeQuery is a command the server answered with an error.
	CodeQuery kernel.Code = "falkordb_query_failed"
	// CodeProtocol is an answer that is not RESP.
	CodeProtocol kernel.Code = "falkordb_protocol_error"
	// CodeTooLarge is an answer to a query that is larger than a caller may be given.
	CodeTooLarge kernel.Code = "falkordb_result_too_large"
	// CodeModel is a KG that the model held cannot describe (an object type it does not know).
	CodeModel kernel.Code = "falkordb_model_unknown"
)

// DefaultTimeout is how long a connection, and then each command, may take.
const DefaultTimeout = 30 * time.Second

// Config is how to reach one FalkorDB. The password is never written by any method of it: String and GoString say who it is for.
type Config struct {
	// Addr is host:port.
	Addr string
	// User is the name of the user (Redis ACL); empty logs in with the password alone.
	User string
	// Password is empty for a server without one.
	Password string
	// TLS speaks TLS to the server; the certificate and the name are checked against CAPEM, or the system's roots when it is empty.
	TLS bool
	// CAPEM is the PEM of the certificate authorities the server's certificate is checked against (optional).
	CAPEM []byte
	// Timeout is the limit of the connection and of each command (0: DefaultTimeout).
	Timeout time.Duration
}

// String names the server without the password.
func (c Config) String() string {
	return fmt.Sprintf("falkordb %s (user %q, tls %t, password %t)", c.Addr, c.User, c.TLS, c.Password != "")
}

// GoString is String, so that %#v does not write the password either.
func (c Config) GoString() string { return c.String() }

// Check says whether the address can be used.
func (c Config) Check() error {
	host, port, err := net.SplitHostPort(c.Addr)
	if err != nil || host == "" || port == "" {
		return kernel.Errorf(CodeConfig, "the address of FalkorDB %q is not host:port", c.Addr)
	}
	if strings.ContainsAny(c.User+c.Password, "\r\n\x00") {
		return kernel.Errorf(CodeConfig, "the user and the password of FalkorDB hold no line break")
	}
	if len(c.CAPEM) > 0 {
		if !c.TLS {
			return kernel.Errorf(CodeConfig, "a certificate authority of FalkorDB needs tls")
		}
		if !x509.NewCertPool().AppendCertsFromPEM(c.CAPEM) {
			return kernel.Errorf(CodeConfig, "the certificate authority of FalkorDB holds no certificate")
		}
	}
	return nil
}

func (c Config) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return DefaultTimeout
}

// Client is one connection to FalkorDB. It is for one goroutine at a time.
type Client struct {
	cfg  Config
	conn net.Conn
	r    *bufio.Reader
}

// Dial connects, speaks TLS when asked, and logs in when there is a password.
func Dial(ctx context.Context, cfg Config) (*Client, error) {
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	target, err := cfg.target(ctx)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: cfg.timeout()}
	conn, err := d.DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, cfg.classify(err, "connect to")
	}
	if cfg.TLS {
		tc, err := cfg.tlsConfig()
		if err != nil {
			_ = conn.Close()
			return nil, err
		}
		hctx, stop := context.WithTimeout(ctx, cfg.timeout())
		defer stop()
		tconn := tls.Client(conn, tc)
		if err := tconn.HandshakeContext(hctx); err != nil {
			_ = conn.Close()
			return nil, kernel.Errorf(CodeTLS, "the TLS handshake with FalkorDB at %s failed: %s", cfg.Addr, cfg.scrub(err.Error()))
		}
		conn = tconn
	}
	c := &Client{cfg: cfg, conn: conn, r: bufio.NewReaderSize(conn, 64<<10)}
	if cfg.Password != "" {
		args := []string{"AUTH", cfg.Password}
		if cfg.User != "" {
			args = []string{"AUTH", cfg.User, cfg.Password}
		}
		if _, err := c.Do(ctx, args...); err != nil {
			_ = conn.Close()
			var se *kernel.Error
			if errors.As(err, &se) && se.Code == CodeQuery {
				return nil, kernel.Errorf(CodeAuth, "FalkorDB at %s did not accept the user and the password", cfg.Addr)
			}
			return nil, err
		}
	}
	return c, nil
}

// target is the address to connect to: the name is resolved here, every address it has must be one a store can be at (not link-local, which
// holds the metadata of clouds, nor multicast, nor unspecified), and the connection goes to the first one as a number, so that a name
// that answers differently the second time is not looked up again.
func (c Config) target(ctx context.Context) (string, error) {
	host, port, _ := net.SplitHostPort(c.Addr)
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return "", kernel.Errorf(CodeUnreachable, "cannot find the address of FalkorDB at %s", c.Addr)
	}
	for i, a := range addrs {
		a = a.Unmap()
		addrs[i] = a
		if a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
			return "", kernel.Errorf(CodeConfig, "FalkorDB at %s resolves to %s, which no store is at (unspecified, multicast or link-local)", c.Addr, a)
		}
	}
	return net.JoinHostPort(addrs[0].String(), port), nil
}

func (c Config) tlsConfig() (*tls.Config, error) {
	host, _, _ := net.SplitHostPort(c.Addr)
	tc := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if len(c.CAPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(c.CAPEM) {
			return nil, kernel.Errorf(CodeConfig, "the certificate authority file of FalkorDB holds no certificate")
		}
		tc.RootCAs = pool
	}
	return tc, nil
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Do sends one command and reads its reply. An error reply of the server is an error of the code CodeQuery.
func (c *Client) Do(ctx context.Context, args ...string) (any, error) {
	return c.do(ctx, budget{left: maxReplyBytes, depth: maxReplyDepth}, args...)
}

// do is Do with the budget of the reply (a query a person writes may be answered with more, and deeper, than what the export asks).
func (c *Client) do(ctx context.Context, lim budget, args ...string) (any, error) {
	limit, release := context.WithTimeout(ctx, c.cfg.timeout()) // the earlier of the limit of the connection and the one of the caller
	defer release()
	deadline, _ := limit.Deadline()
	_ = c.conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if err := writeCommand(c.conn, args); err != nil {
		return nil, c.cfg.classify(err, "write to")
	}
	reply, err := readValue(c.r, 0, &lim)
	var se *serverError
	switch {
	case errors.As(err, &se):
		return nil, kernel.Errorf(CodeQuery, "FalkorDB answered %s: %s", args[0], c.cfg.scrub(truncate(se.text, 300)))
	case err != nil:
		if ctx.Err() != nil {
			return nil, kernel.Errorf(CodeTimeout, "the command to FalkorDB at %s was stopped: %v", c.cfg.Addr, ctx.Err())
		}
		if errors.Is(err, errTooLong) {
			_ = c.conn.Close() // the rest of the reply is still on the wire: this connection is of no more use
			return nil, kernel.Errorf(CodeTooLarge, "the answer of FalkorDB is larger than %d bytes", maxReadBytes)
		}
		var ne net.Error
		if errors.As(err, &ne) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, c.cfg.classify(err, "read from")
		}
		return nil, kernel.Errorf(CodeProtocol, "FalkorDB at %s sent an answer that is not RESP: %s", c.cfg.Addr, c.cfg.scrub(err.Error()))
	}
	return reply, nil
}

// classify turns an error of the network into the code that says what to do about it.
func (c Config) classify(err error, what string) error {
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return kernel.Errorf(CodeTimeout, "FalkorDB at %s did not answer in %s", c.Addr, c.timeout())
	}
	return kernel.Errorf(CodeUnreachable, "cannot %s FalkorDB at %s: %s", what, c.Addr, c.scrub(err.Error()))
}

// scrub takes the password out of a text that may hold it.
func (c Config) scrub(s string) string {
	if c.Password != "" {
		s = strings.ReplaceAll(s, c.Password, "***")
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Check connects, logs in and asks for the list of the graphs, which only a server with the FalkorDB module answers: the test of a
// connection before it is used.
func Test(ctx context.Context, cfg Config) error {
	c, err := Dial(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Do(ctx, "PING"); err != nil {
		return err
	}
	_, err = c.Do(ctx, "GRAPH.LIST")
	return err
}
