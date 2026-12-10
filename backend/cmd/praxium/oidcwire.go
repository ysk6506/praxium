package main

import (
	"flag"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/identity"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/oidc"
)

// The sign-in of the people of a web page (ADR-0221): the server is the resource server of an OpenID Connect provider and takes its access
// tokens beside its own, and it lets the pages of the origins the operator lists call it from the browser. Both are off until a flag turns them on.

// oidcOptions are the flags of the sign-in through an OpenID Connect provider.
type oidcOptions struct {
	issuer, audience, rulesFile, caFile string
	groupsClaim, usernameClaim          string
	skew                                time.Duration
}

// browserOptions are the flags of the calls of the pages from the browser.
type browserOptions struct {
	origins string
	maxAge  time.Duration
}

func (o oidcOptions) enabled() bool { return o.issuer != "" }

// given is the name of the first flag of the sign-in, other than the issuer, that has a value; "" when none has.
func (o oidcOptions) given() string {
	switch {
	case o.audience != "":
		return "oidc-audience"
	case o.rulesFile != "":
		return "oidc-rules-file"
	case o.caFile != "":
		return "oidc-ca-file"
	case o.groupsClaim != "":
		return "oidc-groups-claim"
	case o.usernameClaim != "":
		return "oidc-username-claim"
	case o.skew != 0:
		return "oidc-clock-skew"
	}
	return ""
}

func addOIDCFlags(fs *flag.FlagSet, o *oidcOptions) {
	fs.StringVar(&o.issuer, "oidc-issuer", "", "production mode: sign people in with the access tokens of this OpenID Connect issuer, such as https://id.example.test; "+
		"the server is the resource server only (the page signs in with the provider and sends the token as Authorization: Bearer); keys come from its discovery document (default: off)")
	fs.StringVar(&o.audience, "oidc-audience", "", "-oidc-issuer: the audience (aud) the tokens of this API carry; a token for another audience is refused")
	fs.StringVar(&o.rulesFile, "oidc-rules-file", "", `-oidc-issuer: the JSON file of the rules from groups to roles: {"rules": [{"group": "...", "role": "viewer", "kgs": ["..."], "max_grade": "open"}]}`)
	fs.StringVar(&o.groupsClaim, "oidc-groups-claim", "", "-oidc-issuer: the claim that holds the groups of a person, a list or one text; a.b reaches inside an object (default groups)")
	fs.StringVar(&o.usernameClaim, "oidc-username-claim", "", "-oidc-issuer: the claim the name of the person is made from (default preferred_username)")
	fs.StringVar(&o.caFile, "oidc-ca-file", "", "-oidc-issuer: the PEM file of the certificate authority of the provider, when it is not one this machine trusts")
	fs.DurationVar(&o.skew, "oidc-clock-skew", 0, "-oidc-issuer: how far the clock of the provider may differ from this one, at most 5m (default 1m)")
}

func addBrowserFlags(fs *flag.FlagSet, o *browserOptions) {
	fs.StringVar(&o.origins, "api-allowed-origins", "", "origins of web pages that may call the API from the browser, comma separated, such as https://console.example.test (default: none, CORS is off)")
	fs.DurationVar(&o.maxAge, "api-cors-max-age", 0, "-api-allowed-origins: how long a browser may keep the answer to a preflight, at most 24h (default 10m)")
}

// corsFor reads the flags of the browser origins.
func (o browserOptions) corsFor() (httpapi.CORS, error) {
	list, err := httpapi.ParseCORSOrigins(o.origins)
	if err != nil {
		return httpapi.CORS{}, kernel.Wrap(kernel.CodeInvalidValue, err, "-api-allowed-origins")
	}
	if o.maxAge != 0 && len(list) == 0 {
		return httpapi.CORS{}, kernel.Errorf(kernel.CodeInvalidValue, "-api-cors-max-age belongs to -api-allowed-origins, which is empty")
	}
	if o.maxAge < 0 || o.maxAge > httpapi.MaxCORSMaxAge {
		return httpapi.CORS{}, kernel.Errorf(kernel.CodeInvalidValue, "-api-cors-max-age is from 0 to %s", httpapi.MaxCORSMaxAge)
	}
	return httpapi.CORS{AllowedOrigins: list, MaxAge: o.maxAge}, nil
}

// checkBrowserFlags judges the flags of the sign-in and of the browser origins before anything is opened.
func checkBrowserFlags(o serveOptions, d wiring) error {
	if _, err := o.browser.corsFor(); err != nil {
		return err
	}
	if !o.oidc.enabled() {
		if name := o.oidc.given(); name != "" {
			return kernel.Errorf(kernel.CodeInvalidValue, "-%s belongs to -oidc-issuer, which is not given", name)
		}
		return nil
	}
	if strings.ToLower(strings.TrimSpace(o.mode)) != devauth.ModeProduction {
		return kernel.Errorf(kernel.CodeInvalidValue, "-oidc-issuer belongs to -mode production: development mode takes the one token of -dev-token-file")
	}
	_, _, closeFetch, err := newOIDCParts(o, d, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		return err
	}
	closeFetch()
	return nil
}

// selfOf is the address and port this server listens on as the dialer needs them for the addresses no provider may be reached at: the server's own.
// A name, or an address that is not there yet, stands for every address of this machine at the port.
func selfOf(addr string) []netip.AddrPort {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil
	}
	n, err := net.LookupPort("tcp", port)
	if err != nil || n == 0 {
		return nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		ip = netip.IPv4Unspecified()
	}
	return []netip.AddrPort{netip.AddrPortFrom(ip, uint16(n))}
}

// newOIDCParts makes the verifier and the rules of the sign-in from the flags. The provider is not asked: its documents are read at the first token. The
// connections go through the dialer of the egress package, as those of the sources do: the ranges it always refuses (the metadata services, the
// link-local and multicast addresses), this server's own address, and no plain HTTP but to the loopback.
func newOIDCParts(o serveOptions, d wiring, log *slog.Logger) (*oidc.Verifier, *oidc.Rules, func(), error) {
	c := o.oidc
	if c.audience == "" || c.rulesFile == "" {
		return nil, nil, nil, kernel.Errorf(kernel.CodeInvalidValue, "-oidc-issuer needs -oidc-audience (what the tokens of this API carry in aud) and -oidc-rules-file (which group gets which role)")
	}
	raw, err := d.env.ReadFile(c.rulesFile)
	if err != nil {
		return nil, nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot read the rules of the sign-in (-oidc-rules-file)")
	}
	rules, err := oidc.ParseRules(raw)
	if err != nil {
		return nil, nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "-oidc-rules-file")
	}
	var ca string
	if c.caFile != "" {
		pem, err := d.env.ReadFile(c.caFile)
		if err != nil {
			return nil, nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "cannot read the authority of the provider (-oidc-ca-file)")
		}
		ca = string(pem)
	}
	dialer, err := egress.New(egress.Config{Policy: egress.Policy{Self: selfOf(o.addr)}})
	if err != nil {
		return nil, nil, nil, err
	}
	client, err := egress.NewClient(dialer, egress.ClientOptions{CAPEM: ca, Timeout: 10 * time.Second})
	if err != nil {
		return nil, nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "-oidc-ca-file")
	}
	verifier, err := oidc.New(oidc.Config{
		Issuer: c.issuer, Audience: c.audience, GroupsClaim: c.groupsClaim, UsernameClaim: c.usernameClaim, Skew: c.skew,
		Fetcher: oidc.EgressFetcher{Client: client}, Clock: d.clock, Log: log,
	})
	if err != nil {
		return nil, nil, nil, kernel.Wrap(kernel.CodeInvalidValue, err, "-oidc-issuer")
	}
	return verifier, rules, client.CloseIdleConnections, nil
}

// withOIDC makes the authenticator of a production server that takes the tokens of the provider beside its own. The built-in service is also the
// directory of the people the provider signs in.
func withOIDC(o serveOptions, d wiring, kit authKit, svc *identity.Service, log *slog.Logger) (authKit, error) {
	if !o.oidc.enabled() {
		return kit, nil
	}
	verifier, rules, closeFetch, err := newOIDCParts(o, d, log)
	if err != nil {
		return kit, err
	}
	kit.authn = oidc.Chain{Builtin: svc, OIDC: &oidc.Authenticator{Verifier: verifier, Rules: rules, Directory: svc}}
	kit.name = "built-in+oidc"
	closeKit := kit.close
	kit.close = func() error { closeFetch(); return closeKit() }
	log.Info("sign-in through an OpenID Connect provider is on", slog.String("issuer", o.oidc.issuer), slog.String("audience", o.oidc.audience))
	return kit, nil
}
