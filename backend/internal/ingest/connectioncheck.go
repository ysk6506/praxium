package ingest

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// normalizeConnection checks the connection of the source for its adapter and fills the defaults. The connection it gives
// back is a copy: the one the document was read into is not changed.
func (s Source) normalizeConnection(c *collector) Source {
	switch s.Adapter {
	case AdapterFile:
		if s.Connection != nil {
			s.Connection.checkFileConnection(c, s)
		}
	case AdapterHTTP, AdapterPostgres:
		if s.Connection == nil {
			c.add(ecAdConnMissing, ptr("connection"), Params{"source": s.ID, "adapter": s.Adapter}, "source %s: an %s source needs a connection", s.ID, s.Adapter)
			return s
		}
		cn := *s.Connection
		cn.checkFields(c, s)
		if s.Adapter == AdapterHTTP {
			cn.normalizeHTTP(c, s.ID)
		} else {
			cn.normalizePostgres(c, s.ID)
		}
		s.Connection = &cn
	}
	return s
}

type namedSet struct {
	name string
	set  bool
}

func (cn Connection) httpFields() []namedSet {
	return []namedSet{{"files", cn.Files != nil}, {"base_url", cn.BaseURL != ""}, {"timeout_seconds", cn.TimeoutSeconds != 0}, {"requests_per_second", cn.RequestsPerSecond != 0}, {"max_concurrent_requests", cn.MaxConcurrentRequests != 0}, {"follow_scope", cn.FollowScope != ""},
		{"headers", cn.Headers != nil}, {"auth", cn.Auth != nil},
		{"max_response_bytes", cn.MaxResponseBytes != 0}, {"max_retry_wait_seconds", cn.MaxRetryWaitSeconds != 0},
		{"max_dataset_bytes", cn.MaxDatasetBytes != 0}, {"max_run_seconds", cn.MaxRunSeconds != 0}}
}

func (cn Connection) postgresFields() []namedSet {
	return []namedSet{{"files", cn.Files != nil}, {"host", cn.Host != ""}, {"port", cn.Port != 0}, {"database", cn.Database != ""}, {"credential", cn.Credential != nil},
		{"sslmode", cn.SSLMode != ""}, {"connect_timeout_seconds", cn.ConnectTimeoutSeconds != 0},
		{"statement_timeout_seconds", cn.StatementTimeoutSeconds != 0}, {"lock_timeout_seconds", cn.LockTimeoutSeconds != 0}}
}

// checkFields tells each field that is the other adapter's.
func (cn Connection) checkFields(c *collector, s Source) {
	other := cn.postgresFields()
	if s.Adapter == AdapterPostgres {
		other = cn.httpFields()
	}
	for _, f := range other {
		if f.set {
			c.add(ecAdConnField, ptr("connection", f.name), Params{"source": s.ID, "adapter": s.Adapter, "field": f.name},
				"source %s: connection.%s is not a field of the %s adapter", s.ID, f.name, s.Adapter)
		}
	}
}

// checkFileConnection checks the connection of a file source: it has nothing but files, a plain file name for each dataset it defines (REQ-447).
func (cn Connection) checkFileConnection(c *collector, s Source) {
	for _, f := range append(cn.httpFields()[1:], cn.postgresFields()[1:]...) {
		if f.set {
			c.add(ecAdConnNotFile, ptr("connection", f.name), Params{"source": s.ID, "adapter": s.Adapter},
				"source %s: a file source has only connection.files; %s is a field of another adapter", s.ID, f.name)
		}
	}
	defined := map[string]bool{}
	for _, d := range s.Datasets {
		defined[d.ID] = true
	}
	ids := make([]string, 0, len(cn.Files))
	for id := range cn.Files {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !defined[id] {
			c.add(ecAdFileDataset, ptr("connection", "files", id), Params{"source": s.ID, "dataset": clip(id, idClipAt)},
				"source %s: connection.files names the dataset %q, which the source does not define", s.ID, clip(id, idClipAt))
			continue
		}
		if reason := FileNameProblem(cn.Files[id]); reason != "" {
			c.add(ecAdFileName, ptr("connection", "files", id), Params{"source": s.ID, "dataset": id, "reason": reason},
				"source %s: the file of dataset %s %s", s.ID, id, reason)
		}
	}
}

// MaxFileName is the longest name of a file of the input folder.
const MaxFileName = 255

// FileNameProblem says why a text is no name of a file of the input folder, or "": a file source names a file and never a path, so that a definition
// cannot reach a file outside the folder (REQ-447). It ends a sentence that starts with a subject.
func FileNameProblem(name string) string {
	switch {
	case name == "":
		return "has no file name"
	case len(name) > MaxFileName:
		return "has a file name longer than " + strconv.Itoa(MaxFileName) + " bytes"
	case name == "." || name == ".." || strings.HasPrefix(name, "."):
		return "has a file name that starts with a dot; a hidden file or a folder is not in the input folder's reach"
	case strings.ContainsAny(name, `/\:`):
		return "has a name that holds a path (a /, a \\ or a :); give the name of the file in the input folder, not its path"
	case hasControl(name) || !utf8.ValidString(name):
		return "has a file name with a control character or bytes that are no text"
	}
	return ""
}

// require records that a field the connection needs is not given.
func (c *collector) require(source, adapter, field string, given bool) bool {
	if !given {
		c.add(ecAdConnRequired, ptr("connection", field), Params{"source": source, "adapter": adapter, "field": field},
			"source %s: the %s adapter needs connection.%s", source, adapter, field)
	}
	return given
}

func (cn *Connection) normalizeHTTP(c *collector, id string) {
	if c.require(id, AdapterHTTP, "base_url", cn.BaseURL != "") {
		if reason := baseURLProblem(cn.BaseURL); reason != "" {
			c.add(ecAdBaseURL, ptr("connection", "base_url"), Params{"source": id, "reason": reason}, "source %s: base_url %s", id, reason)
		}
	}
	cn.checkCA(c, id)
	cn.checkTLS(c, id, strings.HasPrefix(strings.ToLower(cn.BaseURL), "https://"))
	cn.checkHeaders(c, id)
	c.intOr(id, "timeout_seconds", &cn.TimeoutSeconds, 1, 3600, DefaultHTTPTimeoutSeconds)
	cn.RequestsPerSecond = defaultedF(c.checkRange(ecAdRange, Params{"source": id}, "requests_per_second", ptr("connection", "requests_per_second"), cn.RequestsPerSecond, numBounds{0.01, 1000}), cn.RequestsPerSecond, DefaultRequestsPerSecond)
	c.intOr(id, "max_concurrent_requests", &cn.MaxConcurrentRequests, 1, MaxConcurrentCeiling, DefaultMaxConcurrent)
	cn.checkFollowScope(c, id)
	c.intOr(id, "max_response_bytes", &cn.MaxResponseBytes, 1<<10, MaxResponseBytesLimit, DefaultMaxResponseBytes)
	c.intOr(id, "max_retry_wait_seconds", &cn.MaxRetryWaitSeconds, 1, 3600, DefaultMaxRetryWaitSeconds)
	c.intOr(id, "max_dataset_bytes", &cn.MaxDatasetBytes, 1<<20, MaxDatasetBytesLimit, DefaultMaxDatasetBytes)
	c.intOr(id, "max_run_seconds", &cn.MaxRunSeconds, 60, MaxRunSecondsLimit, DefaultMaxRunSeconds)
	a := Auth{Kind: AuthNone}
	if cn.Auth != nil {
		a = *cn.Auth
	}
	cn.Auth = a.normalize(c, id)
}

// intOr checks a whole number of the connection that is optional and gives it its default when it was not given or was
// refused (a refused one has its error).
func (c *collector) intOr(id, field string, v *int, lo, hi, def int) {
	if !c.checkRange(ecAdRange, Params{"source": id}, field, ptr("connection", field), float64(*v), numBounds{float64(lo), float64(hi)}) || *v == 0 {
		*v = def
	}
}

func defaultedF(ok bool, v, def float64) float64 {
	if !ok || v == 0 {
		return def
	}
	return v
}

// baseURLProblem says why a text is no base address, or "". It ends a sentence that starts with the field.
func baseURLProblem(raw string) string {
	if hasControl(raw) {
		return "has a space or a control character"
	}
	if strings.ContainsAny(raw, "{}") {
		return "has a { or a }"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Opaque != "" {
		return "is not an address"
	}
	return parsedURLProblem(u)
}

func parsedURLProblem(u *url.URL) string {
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return "has to begin with http:// or https://"
	case u.Hostname() == "":
		return "has no host"
	case u.User != nil:
		return "has a user name or a password in it; credentials come from a secret"
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "has a query or a fragment; the base address ends in a path, and the query is the request's"
	case !portOK(u.Port()):
		return "has a port that is not from 1 to 65535"
	case u.Path != "" && !pathOK(u.Path):
		return "has a path with //, a backslash, or a . or .. step"
	}
	return ""
}

func portOK(p string) bool {
	if p == "" {
		return true
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// pathOK tells whether a path is plain: no empty step, no backslash and no step that goes up or stays.
func pathOK(p string) bool {
	if strings.Contains(p, `\`) || strings.Contains(p, "//") {
		return false
	}
	for _, step := range strings.Split(p, "/") {
		if step == "." || step == ".." {
			return false
		}
	}
	return true
}

// checkCA checks the certificates the definition holds; the key of a certificate is no part of one.
func (cn Connection) checkCA(c *collector, id string) {
	if cn.CAPEM == "" {
		return
	}
	if reason := caProblem(cn.CAPEM); reason != "" {
		c.add(ecAdCAPEM, ptr("connection", "ca_pem"), Params{"source": id, "reason": reason}, "source %s: ca_pem %s", id, reason)
	}
}

// checkTLS checks the pins of the connection and writes them in the form they are compared in, each once. uses says
// whether the connection uses TLS at all: a pin of a connection without it is a mistake that would make a person believe
// the connection is protected.
func (cn *Connection) checkTLS(c *collector, id string, uses bool) {
	if cn.TLS == nil {
		return
	}
	bad := func(reason string, steps ...any) {
		c.add(ecAdTLSPins, ptr(steps...), Params{"source": id, "reason": reason}, "source %s: tls.pins %s", id, reason)
	}
	pins := cn.TLS.Pins
	switch {
	case len(pins) == 0:
		bad("has no pin; give one to eight, or leave tls out", "connection", "tls", "pins")
		return
	case len(pins) > MaxTLSPins:
		bad("has more than "+strconv.Itoa(MaxTLSPins)+" pins", "connection", "tls", "pins")
		return
	case cn.CAPEM != "":
		bad("is given together with ca_pem; the pins replace the verification against an authority, so give one of them", "connection", "tls", "pins")
		return
	case !uses:
		bad("is given for a connection without TLS, which has no certificate to pin", "connection", "tls", "pins")
		return
	}
	seen := map[string]bool{}
	canonical := make([]string, 0, len(pins))
	for i, p := range pins {
		pin, ok := normalizePin(p)
		if !ok {
			bad("has an item that is not sha256/ and the base64 of a 32-byte hash", "connection", "tls", "pins", i)
			return
		}
		if !seen[pin] {
			seen[pin] = true
			canonical = append(canonical, pin)
		}
	}
	cn.TLS = &ConnectionTLS{Pins: canonical}
}

// normalizePin reads a pin ("sha256/" and the base64 of 32 bytes) and writes it the one way it is compared in.
func normalizePin(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, "sha256/")
	if !ok {
		return "", false
	}
	raw, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(raw) != sha256.Size {
		return "", false
	}
	return "sha256/" + base64.StdEncoding.EncodeToString(raw), true
}

func caProblem(text string) string {
	rest, n := []byte(text), 0
	for {
		block, more := pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return "has a " + clip(block.Type, idClipAt) + " in it; only certificates belong in a definition, and a private key never does"
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "has a certificate that cannot be read"
		}
		n++
		rest = more
	}
	if n == 0 {
		return "has no certificate in PEM form"
	}
	if strings.TrimSpace(string(rest)) != "" {
		return "has text after the last certificate"
	}
	return ""
}

func (cn Connection) checkHeaders(c *collector, id string) {
	checkHeaderTexts(c, id, []any{"connection", "headers"}, cn.Headers)
}

func (cn *Connection) normalizePostgres(c *collector, id string) {
	if c.require(id, AdapterPostgres, "host", cn.Host != "") {
		if reason := hostProblem(cn.Host); reason != "" {
			c.add(ecAdHost, ptr("connection", "host"), Params{"source": id, "reason": reason}, "source %s: host %s", id, reason)
		}
	}
	if cn.Port != 0 && (cn.Port < 1 || cn.Port > 65535) {
		c.add(ecAdPort, ptr("connection", "port"), Params{"source": id, "port": cn.Port}, "source %s: port %d is not from 1 to 65535", id, cn.Port)
	} else if cn.Port == 0 {
		cn.Port = DefaultPostgresPort
	}
	if c.require(id, AdapterPostgres, "database", cn.Database != "") && (len(cn.Database) > 63 || strings.ContainsFunc(cn.Database, func(r rune) bool { return r < ' ' })) {
		c.add(ecAdConnRequired, ptr("connection", "database"), Params{"source": id, "adapter": AdapterPostgres, "field": "database"},
			"source %s: connection.database is not a database name (at most 63 bytes, no control character)", id)
	}
	cn.checkPostgresCredential(c, id)
	cn.checkSSL(c, id)
	cn.checkCA(c, id)
	cn.checkTLS(c, id, cn.SSLMode != SSLDisable)
	c.intOr(id, "connect_timeout_seconds", &cn.ConnectTimeoutSeconds, 1, 300, DefaultConnectSeconds)
	c.intOr(id, "statement_timeout_seconds", &cn.StatementTimeoutSeconds, 1, 3600, DefaultStatementSeconds)
	c.intOr(id, "lock_timeout_seconds", &cn.LockTimeoutSeconds, 1, 300, DefaultLockSeconds)
}

// checkPostgresCredential: the account and the password come from a secret, so a connection with none is refused.
func (cn Connection) checkPostgresCredential(c *collector, id string) {
	if cn.Credential == nil || cn.Credential.SecretID == "" {
		c.add(ecAdConnRequired, ptr("connection", "credential"), Params{"source": id, "adapter": AdapterPostgres, "field": "credential"},
			"source %s: the postgres adapter needs connection.credential, the secret of the account and its password (a connection with no password is not read)", id)
		return
	}
	c.checkID(ecAdSecretID, ptr("connection", "credential", "secret_id"), "secret", cn.Credential.SecretID, Params{"source": id, "field": "connection.credential.secret_id"})
}

func (cn *Connection) checkSSL(c *collector, id string) {
	supported := []string{SSLVerifyFull, SSLDisable}
	switch {
	case cn.SSLMode == "":
		cn.SSLMode = SSLVerifyFull
	case !containsString(supported, cn.SSLMode):
		c.add(ecAdSSLMode, ptr("connection", "sslmode"), Params{"source": id, "sslmode": clip(cn.SSLMode, idClipAt), "supported": supported},
			"source %s: sslmode %q is none of verify-full, disable", id, clip(cn.SSLMode, idClipAt))
	case cn.SSLMode == SSLDisable && cn.CAPEM != "":
		c.add(ecAdCAPEM, ptr("connection", "ca_pem"), Params{"source": id, "reason": "is given with sslmode disable, which uses no TLS"}, "source %s: ca_pem is given with sslmode disable, which uses no TLS", id)
	}
}

// hostProblem says why a text is not one host name or IP address, or "".
func hostProblem(h string) string {
	switch {
	case len(h) > 253:
		return "is longer than 253 bytes"
	case strings.ContainsAny(h, ",/@\\?#=[]'\"{}") || hasControl(h):
		return "has a character a host does not have (a comma, a slash, @ and the like); give one name or one IP address"
	case strings.Contains(h, ":"):
		if _, err := netip.ParseAddr(h); err != nil {
			return "has a colon and is no IPv6 address; the port is its own field"
		}
	}
	return ""
}
