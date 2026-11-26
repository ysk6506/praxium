package pgconn

import (
	"net/netip"
	"path/filepath"
	"strings"

	"github.com/lib/pq"

	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// defaultPort is the port the driver uses when the connection string names none.
const defaultPort = 5432

// Endpoint is one server a connection string names, as the driver would reach it. Local is a server on this machine:
// a Unix socket, the name "localhost" (the driver's default host too) or a loopback address. Addr is the IP address the
// driver connects to when the host is one or hostaddr names one; otherwise Host is a name the driver looks up. The
// Endpoint is not a secret, but the connection string it came from is.
type Endpoint struct {
	Host  string
	Addr  netip.Addr
	Port  uint16
	Local bool
}

// Endpoints reads every server a connection string names, with the parser of the driver the store uses (the URL and
// key=value forms, several hosts, the driver's defaults and its PG* environment variables, as InspectTLS reads them).
// It connects to nothing, and the error never carries the string.
func Endpoints(dsn string) ([]Endpoint, error) {
	cfg, err := pq.NewConfig(dsn)
	if err != nil {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the DSN cannot be read as a PostgreSQL connection string (its text is not shown)")
	}
	out := []Endpoint{endpointOf(cfg.Host, cfg.Hostaddr, cfg.Port)}
	for _, m := range cfg.Multi {
		out = append(out, endpointOf(m.Host, m.Hostaddr, m.Port))
	}
	return out, nil
}

func endpointOf(host string, addr netip.Addr, port uint16) Endpoint {
	if port == 0 {
		port = defaultPort
	}
	host = strings.TrimSpace(host)
	e := Endpoint{Host: host, Port: port}
	if addr.IsValid() {
		e.Addr = addr.WithZone("").Unmap()
		e.Local = e.Addr.IsLoopback()
		return e
	}
	switch {
	case host == "" || strings.EqualFold(host, "localhost"):
		e.Local = true
	case filepath.IsAbs(host) || strings.HasPrefix(host, "@"):
		e.Local = true // a Unix socket
	default:
		if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
			e.Addr = ip.WithZone("").Unmap()
			e.Local = e.Addr.IsLoopback()
		}
	}
	return e
}
