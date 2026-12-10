package httpapi

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// Cross-origin calls of a web page from another address (ADR-0221). The API takes the token in a header, never a cookie, so a page that is
// let in cannot be made to act by another site; what CORS decides is only which pages the browser lets read the answers. It is off until the
// operator lists the origins, and then it answers the preflight of an origin on the list and puts the headers on the answers to it. An origin is
// matched whole and never by a pattern; "*" and "null" are not origins that can be listed; and no answer ever allows credentials.

// CORS is the settings of the cross-origin calls of the browsers.
type CORS struct {
	// AllowedOrigins are the origins of the pages that may call the API, as ParseCORSOrigins writes them. Empty means CORS is off: no
	// header is added, and the browser refuses what a page of another origin asks.
	AllowedOrigins []string
	// MaxAge is how long a browser may keep the answer to a preflight; zero is DefaultCORSMaxAge.
	MaxAge time.Duration
}

// The bounds of the time a preflight may be kept. The browsers cap it themselves (two hours in Chrome); a longer time only says what they
// would not do.
const (
	DefaultCORSMaxAge = 10 * time.Minute
	MaxCORSMaxAge     = 24 * time.Hour
)

// What the API lets a page ask for and read. The headers are those the routes read (Authorization, Idempotency-Key, If-Match, If-None-Match,
// Last-Event-ID for the stream of events, Traceparent) and those that tell what is in the body; the exposed ones are those the routes
// answer with that a page needs (the tag of a version, where a new thing is, how long to wait, what is left of the limit, whether the answer
// is a replay, the trace to quote to the operator).
const (
	corsMethods      = "GET, POST, PUT, PATCH, DELETE"
	corsAllowHeaders = "Authorization, Content-Type, Accept, Idempotency-Key, If-Match, If-None-Match, Last-Event-ID, Traceparent"
	corsExposed      = "ETag, Location, Content-Location, Retry-After, RateLimit, RateLimit-Policy, Idempotent-Replayed, X-Trace-Id"
)

// ParseCORSOrigins reads a comma separated list of origins such as https://console.example.test and gives them in the form they are compared in
// (lower case, no end slash). An entry that is not an origin (a scheme and a host, a port perhaps, no path, query or user information), or is
// "*" or "null", is an error that names it.
func ParseCORSOrigins(text string) ([]string, error) {
	var out []string
	for _, entry := range strings.Split(text, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		origin, ok := normalOrigin(entry)
		if !ok {
			return nil, kernel.Errorf(kernel.CodeInvalidValue, "%q is not an origin that can be allowed: write a scheme, a host and perhaps a port, such as https://console.example.test (no *, no path)", entry)
		}
		out = append(out, origin)
	}
	return out, nil
}

// normalOrigin is the form of an origin that is compared: scheme and host in lower case, with the port when there is one.
func normalOrigin(text string) (string, bool) {
	u, err := url.Parse(text)
	if err != nil || !plainOrigin(u) || strings.HasSuffix(text, "/") || !validPort(u.Port()) {
		return "", false
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), true
}

// plainOrigin says that u is only a scheme, a host and perhaps a port: no wildcard, path, query, fragment or user.
func plainOrigin(u *url.URL) bool {
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Hostname() == "" || strings.Contains(u.Host, "*") || u.User != nil || u.Opaque != "" {
		return false
	}
	return (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
}

// validPort accepts no port or a number from 1 to 65535.
func validPort(port string) bool {
	if port == "" {
		return true
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

// corsPolicy is CORS in the form the middleware uses.
type corsPolicy struct {
	origins map[string]bool
	maxAge  string
	// noted keeps the origins that were refused and put in the log, so that a page that is not allowed is told once and not at every call.
	noted sync.Map
	count int64
	mu    sync.Mutex
}

// maxNotedOrigins bounds what the log says of refused origins.
const maxNotedOrigins = 64

func (s *Server) setCORS(c CORS) error {
	if len(c.AllowedOrigins) == 0 {
		return nil
	}
	age := c.MaxAge
	if age == 0 {
		age = DefaultCORSMaxAge
	}
	if age < 0 || age > MaxCORSMaxAge {
		return kernel.Errorf(kernel.CodeInvalidValue, "the time a preflight is kept is from 0 to %s", MaxCORSMaxAge)
	}
	p := &corsPolicy{origins: map[string]bool{}, maxAge: strconv.Itoa(int(age / time.Second))}
	for _, o := range c.AllowedOrigins {
		origin, ok := normalOrigin(o)
		if !ok {
			return kernel.Errorf(kernel.CodeInvalidValue, "%q is not an origin that can be allowed", o)
		}
		p.origins[origin] = true
	}
	s.cors = p
	return nil
}

// note says once, in the log, that a page of this origin was not let in.
func (p *corsPolicy) note(s *Server, origin string) {
	if len(origin) > 256 {
		origin = origin[:256]
	}
	p.mu.Lock()
	full := p.count >= maxNotedOrigins
	p.mu.Unlock()
	if full {
		return
	}
	if _, seen := p.noted.LoadOrStore(origin, true); seen {
		return
	}
	p.mu.Lock()
	p.count++
	p.mu.Unlock()
	s.log.Info("a page of an origin that is not allowed called the API; list it in -api-allowed-origins if it should", "origin", origin)
}

// corsMiddleware answers the preflight of an origin that is allowed and puts the headers on the answers to it. It looks at the paths of the API
// only (the MCP interface has its own rule, and the web UI is of the same origin).
func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	p := s.cors
	if p == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, apiPrefix) {
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Add("Vary", "Origin")
		origins := r.Header.Values("Origin")
		if len(origins) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		allowed := len(origins) == 1 && p.origins[strings.ToLower(origins[0])]
		if !allowed {
			p.note(s, origins[0])
		}
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			h.Add("Vary", "Access-Control-Request-Method")
			h.Add("Vary", "Access-Control-Request-Headers")
			if !allowed {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			h.Set("Access-Control-Allow-Origin", origins[0])
			h.Set("Access-Control-Allow-Methods", corsMethods)
			h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
			h.Set("Access-Control-Max-Age", p.maxAge)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if allowed {
			h.Set("Access-Control-Allow-Origin", origins[0])
			h.Set("Access-Control-Expose-Headers", corsExposed)
		}
		next.ServeHTTP(w, r)
	})
}
