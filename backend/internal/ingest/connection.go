package ingest

// The form of the definition of an HTTP source and of a PostgreSQL source (ADR-0090, sources-and-adapters.md 2). These
// are data and the check of them: nothing here opens a connection or knows the network. An adapter is given the values.

// The adapters a source definition names.
const (
	AdapterFile     = "file"
	AdapterHTTP     = "http"
	AdapterPostgres = "postgres"
)

// The kinds of the authentication of an HTTP source.
const (
	AuthNone         = "none"
	AuthBearer       = "bearer"
	AuthBasic        = "basic"
	AuthHeader       = "header"
	AuthTokenRequest = "token_request"
	// AuthCustom sends nothing by itself: the secret goes only where the definition puts it (auth.headers and the
	// placeholders of a body).
	AuthCustom = "custom"
)

// Where the credentials of a token request go, where the token is read from, and how a token is sent.
const (
	CredentialsInBody  = "body"
	CredentialsInBasic = "basic"
	TokenFromPath      = "path"
	TokenFromBody      = "body"
	SendHeader         = "header"
	SendTemplate       = "template"
)

// The kinds of the pagination of an HTTP dataset.
const (
	PageNone       = "none"
	PagePage       = "page"
	PageOffset     = "offset"
	PageCursor     = "cursor"
	PageNextURL    = "next_url"
	PageLinkHeader = "link_header"
)

// The methods of an HTTP request and the places a cursor may be sent.
const (
	MethodGet  = "GET"
	MethodPost = "POST"
	InQuery    = "query"
	InBody     = "body"
)

// The modes of the TLS of a PostgreSQL connection. A definition has no way to lower the check of the certificate; whether
// disable is allowed is for the operator's setting.
const (
	SSLVerifyFull = "verify-full"
	SSLDisable    = "disable"
)

// The values that stand where a definition does not give one (ADR-0090). They are starting values to be measured, and
// every one of them can be set in the definition.
const (
	DefaultHTTPTimeoutSeconds  = 30
	DefaultRequestsPerSecond   = 5.0
	DefaultMaxConcurrent       = 1
	MaxConcurrentCeiling       = 8
	DefaultMaxResponseBytes    = 16 << 20
	DefaultMaxRetryWaitSeconds = 60
	// DefaultMaxDatasetBytes is the most one dataset may take in over all its responses, after they are unpacked, and DefaultMaxRunSeconds the
	// longest the reading of a run of the source may take (REQ-488). A definition may set them up to MaxDatasetBytesLimit and MaxRunSecondsLimit.
	DefaultMaxDatasetBytes  = 2 << 30
	DefaultMaxRunSeconds    = 2 * 3600
	DefaultMaxPages         = 1000
	DefaultPostgresPort     = 5432
	DefaultConnectSeconds   = 10
	DefaultStatementSeconds = 60
	DefaultLockSeconds      = 5
)

// MaxResponseBytesLimit is the most a definition may set max_response_bytes to (ADR-0097). The adapter reads a response as
// a stream, so the memory of a read does not depend on it; the limit bounds how long one response holds a connection and
// how much a source may send.
const MaxResponseBytesLimit = 256 << 20

// MaxDatasetBytesLimit and MaxRunSecondsLimit are the most a definition may set max_dataset_bytes and max_run_seconds to (REQ-488).
const (
	MaxDatasetBytesLimit = 64 << 30
	MaxRunSecondsLimit   = 6 * 3600
)

// SecretRef names a secret of the store; the definition holds the name and never the value. It is read where the
// adapter builds its request, and only there.
type SecretRef struct {
	SecretID string `json:"secret_id"`
}

// Connection is where and how a source is reached. The fields of the HTTP adapter and those of the PostgreSQL adapter
// are in one type so that a field of the other adapter is told as that; a file source has none.
type Connection struct {
	// HTTP.
	BaseURL string `json:"base_url,omitempty"`
	// CAPEM is the certificate or certificates that sign the server's: the only ones trusted when it is given, in place
	// of the system's. HTTP and PostgreSQL both have it.
	CAPEM string `json:"ca_pem,omitempty"`
	// TLS names the certificates of the server that are accepted in place of verifying its chain, its name and its dates
	// (ADR-0105). HTTP and PostgreSQL both have it; it is not given together with CAPEM or without TLS.
	TLS *ConnectionTLS `json:"tls,omitempty"`
	// TimeoutSeconds is how long one request may take.
	TimeoutSeconds    int     `json:"timeout_seconds,omitempty"`
	RequestsPerSecond float64 `json:"requests_per_second,omitempty"`
	// MaxConcurrentRequests is the most requests that are on their way to the source at once: from 1 to 8, and 1 where it is not
	// given (one request at a time). The requests a second still hold, whatever this is.
	MaxConcurrentRequests int `json:"max_concurrent_requests,omitempty"`
	// FollowScope is how far a link the source gave may be followed (ADR-0239): base_path (the default) is the places under the path of
	// base_url, and origin is the whole server of base_url. A link to another server is never followed, whatever this is.
	FollowScope string            `json:"follow_scope,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	Auth        *Auth             `json:"auth,omitempty"`
	// MaxResponseBytes is the most one response may have after it is unpacked.
	MaxResponseBytes int `json:"max_response_bytes,omitempty"`
	// Files are the files of a file source: the dataset id and the name of its file in the input folder of the server (-source-inbox), a plain name with
	// no path (REQ-447). The command line's -input says the file of a dataset by a path of its own and takes the place of the name.
	Files map[string]string `json:"files,omitempty"`
	// MaxDatasetBytes is the most the responses of one dataset may have all together, after they are unpacked, and MaxRunSeconds the longest
	// the reading of one run of the source may take (REQ-488). A read that passes either ends the dataset as not complete.
	MaxDatasetBytes int `json:"max_dataset_bytes,omitempty"`
	MaxRunSeconds   int `json:"max_run_seconds,omitempty"`
	// MaxRetryWaitSeconds is the longest the reader waits for one retry, whatever Retry-After says.
	MaxRetryWaitSeconds int `json:"max_retry_wait_seconds,omitempty"`

	// PostgreSQL.
	Host                    string     `json:"host,omitempty"`
	Port                    int        `json:"port,omitempty"`
	Database                string     `json:"database,omitempty"`
	Credential              *SecretRef `json:"credential,omitempty"`
	SSLMode                 string     `json:"sslmode,omitempty"`
	ConnectTimeoutSeconds   int        `json:"connect_timeout_seconds,omitempty"`
	StatementTimeoutSeconds int        `json:"statement_timeout_seconds,omitempty"`
	LockTimeoutSeconds      int        `json:"lock_timeout_seconds,omitempty"`
}

// MaxTLSPins is how many pins a connection may name: several, so that a key can be replaced without a gap.
const MaxTLSPins = 8

// ConnectionTLS is what a connection says about the certificate of its server beyond the default (verify it against the
// system's authorities, or against ca_pem).
type ConnectionTLS struct {
	// Pins are the public keys of the certificates the server may present, each as "sha256/" and the base64 of the SHA-256 of
	// the SubjectPublicKeyInfo of the certificate. With a pin the chain, the name and the dates of the certificate are not
	// looked at: only whether its public key is one of the pins. It is to be used for a server whose certificate cannot be
	// verified (a self-signed one, a name that does not match), and it holds although the certificate has expired.
	Pins []string `json:"pins,omitempty"`
}

// Auth is how an HTTP source is signed in to. Kind says which of the other fields are read: bearer and header send a
// token secret, basic sends a password secret, token_request asks for a token with a secret first, and custom sends
// nothing by itself.
type Auth struct {
	Kind       string     `json:"kind"`
	Credential *SecretRef `json:"credential,omitempty"`
	// Header and Prefix are for the kind header: the name of the header and the text before the token.
	Header string `json:"header,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	// Request, TokenPath, TokenFrom, Send, SendHeader and SendPrefix are for the kind token_request.
	Request   *TokenRequest `json:"request,omitempty"`
	TokenPath string        `json:"token_path,omitempty"`
	// TokenFrom is where the token is in the answer: at TokenPath (path, the default) or the whole body, which is a JSON
	// text (body).
	TokenFrom string `json:"token_from,omitempty"`
	// ExpiresInPath is where the answer tells for how many seconds the token holds (a number or a text of digits), and the
	// token is asked for again before that. Without it the token is asked for again only when the source refuses it (401).
	ExpiresInPath string `json:"expires_in_path,omitempty"`
	// Send is how the token goes on the requests for data: in the header SendHeader names (header, the default), or
	// only where a placeholder or Headers puts it (template).
	Send       string `json:"send,omitempty"`
	SendHeader string `json:"send_header,omitempty"`
	// SendPrefix is the text before the token in the header it is sent in; it is "Bearer " when it is not given and
	// may be given as the empty text.
	SendPrefix *string `json:"send_prefix,omitempty"`
	// Headers are the headers a value of the secret or the token goes in, besides the one the kind sends: for the kinds
	// custom and token_request.
	Headers []SecretHeader `json:"headers,omitempty"`
}

// SecretHeader is a header a secret or the token is sent in: its name, where its value comes from (credential.<field> or
// token) and the text before the value.
type SecretHeader struct {
	Name   string `json:"name"`
	From   string `json:"from"`
	Prefix string `json:"prefix,omitempty"`
}

// TokenRequest is the request that gives a token: a POST to a path under the base address (Path, the host of the API) or to a
// whole address (URL), which may be another host: the authentication server (ADR-0106). The credentials go in the body
// (CredentialsIn body, the default: the body is a JSON tree or, as a form, a flat map, and a value that is exactly
// {{credential.<field>}} is replaced by that field of the secret, as a value and never as a part of a text) or in an
// Authorization: Basic header (basic: the request may have no body).
type TokenRequest struct {
	// Path is the path of the request under the base address; URL is the whole address of it, https:// or http://, with a
	// path and nothing else. One of the two is given. The host and the port of URL are the origin of the token request, and
	// it may differ from the origin of base_url.
	Path string `json:"path,omitempty"`
	URL  string `json:"url,omitempty"`
	// CAPEM is the certificate authority of the token server: the only one trusted for it when it is given, in place of the
	// system's. It is read when URL is another origin than base_url; the ca_pem of the connection is the API's and never
	// the token server's.
	CAPEM string `json:"ca_pem,omitempty"`
	// Headers are the headers of the token request only, as texts. When the token goes to another host the headers of the
	// connection are not sent to it; these are.
	Headers       map[string]string `json:"headers,omitempty"`
	Format        string            `json:"format,omitempty"`
	CredentialsIn string            `json:"credentials_in,omitempty"`
	Body          map[string]any    `json:"body,omitempty"`
}

// Request is the request an HTTP dataset reads with: the method (GET unless the dataset says it reads with POST), the
// path under the base address, the query, and for a POST the body.
type Request struct {
	Method string `json:"method,omitempty"`
	Path   string `json:"path,omitempty"`
	// Follow is the whole address of the request, which a value that an earlier step gave is: "{from.href}" and nothing else (ADR-0239).
	// It is used in place of path, and only on a step that has values from the one before.
	Follow string `json:"follow,omitempty"`
	// OnNotFound skip passes over a value of the step before for which this request answers 404, as the same field of a dataset does.
	OnNotFound string            `json:"on_not_found,omitempty"`
	Query      map[string]string `json:"query,omitempty"`
	Body       map[string]any    `json:"body,omitempty"`
	// Format is how a POST body is written on the wire: json (the default) or form (application/x-www-form-urlencoded, for an
	// API that takes the body as a form only, ADR-0239). A form body is a flat map: a value is a text, a number, a boolean or a
	// list of those, and a list sends the name once for each of its values.
	Format string `json:"format,omitempty"`
}

// Pagination is how an HTTP dataset is read page after page. Kind says which of the other fields are read:
//
//	none        one response
//	page        page_param, size_param, size, first_page (0 or 1), total_path (optional)
//	offset      offset_param, size_param, size, total_path (optional)
//	cursor      cursor_param, cursor_in (query or body), next_cursor_path, size_param and size (optional)
//	next_url    next_path, size_param and size (optional)
//	link_header rel (default next), size_param and size (optional)
type Pagination struct {
	Kind        string `json:"kind"`
	PageParam   string `json:"page_param,omitempty"`
	OffsetParam string `json:"offset_param,omitempty"`
	SizeParam   string `json:"size_param,omitempty"`
	Size        int    `json:"size,omitempty"`
	FirstPage   *int   `json:"first_page,omitempty"`
	TotalPath   string `json:"total_path,omitempty"`
	CursorParam string `json:"cursor_param,omitempty"`
	CursorIn    string `json:"cursor_in,omitempty"`
	// ParamsIn is where the page number, the offset, the size and the cursor go: in the query (the default) or in the body of a
	// POST. In the body, each name is a path into the JSON of the body (params.page puts page in the object params), and the
	// objects on the way are made when the body has none. cursor_in is the older way to say it for a cursor, and its name is one
	// key of the body, with no path.
	ParamsIn       string `json:"params_in,omitempty"`
	NextCursorPath string `json:"next_cursor_path,omitempty"`
	NextPath       string `json:"next_path,omitempty"`
	Rel            string `json:"rel,omitempty"`
	// MaxPages is the most requests one read of the dataset makes; the read that goes over it is not complete.
	MaxPages int `json:"max_pages,omitempty"`
}
