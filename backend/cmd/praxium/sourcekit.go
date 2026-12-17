package main

import (
	"context"
	"errors"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"log/slog"
	"net"
	"net/netip"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/graph"
	"github.com/ysk6506/praxium/backend/internal/httpsource"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/ingestsvc"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
)

// The assembly of what a server reads its sources with (ADR-0133). The server holds no file of the data folder open and
// no lock of it but the mark SERVING (ADR-0252): each run reads the definition store and the secret store as they are when it starts, so `praxium secret
// put` goes on while the server runs and the next run sees it; the definitions change through the server, as proposals.

// sourceKit is what a server started with -source-ingestion keeps for its runs: where the definitions, the secrets and the
// key are, and the parts of the egress policy that do not change while it runs.
type sourceKit struct {
	w   wiring
	loc secretLocation
	// hookLoc is where the keys of the receiving webhooks are: the data folder and the webhook key file (-webhook-key-file; empty is the default place).
	hookLoc secretLocation
	// self is the address the server listens on; no source may reach it (ADR-0091, the twelfth risk).
	self netip.AddrPort
	// plain and deny are the operator's lists (-source-plaintext-ranges, -source-deny-ranges).
	plain, deny []netip.Prefix
	// ownDB are the servers of the product's own PostgreSQL, which no source may reach either (D14).
	ownDB []pgconn.Endpoint
	// resolve looks a name up; it is the system's resolver, and a test gives its own.
	resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	rng     kernel.Rng
	// inbox is the input folder the file sources read from (-source-inbox); nil when there is none.
	inbox *inboxFolder
	// gates are the gates of the hosts the http sources read, which every read of this server shares (ADR-0239); made when first asked for.
	gatesOnce sync.Once
	gates     *httpsource.HostGates
	// log is where the audit lines of the use of secrets go; nil writes none.
	log *slog.Logger
	// audit is the durable audit record, where each open of a secret is written as well (ADR-0194 7); nil writes none.
	audit access.AuditLog
	// take gives the bundle of the definitions a run takes (ADR-0156): a server's follows the head first and gives the bundle it holds
	// then. Nil reads the head of the folder into a bundle of the run's own (a kit made without a server).
	take func(ctx context.Context) (*held, error)
	// bring brings a KG to the set of a bundle (pgFollow.bringKG); nil brings nothing (a kit without a PostgreSQL store).
	bring func(ctx context.Context, b *held, kg graph.KGID) error
	// keep keeps the bundle of a run until the run lets it go (holder.take, ADR-0162); nil keeps nothing.
	keep func(b *held) func()
	// trial are the limits of the trial ingests (ADR-0245), checked when the kit is made.
	trial httpapi.TrialLimits
}

// newSourceKit puts the kit together once the server listens on addr.
func newSourceKit(o serveOptions, w wiring, addr net.Addr) (*sourceKit, error) {
	self, err := netip.ParseAddrPort(addr.String())
	if err != nil || self.Port() == 0 {
		return nil, kernel.Errorf(kernel.CodeInternal, "cannot tell the address the server listens on, which no source may reach")
	}
	plain, deny, err := o.sources.ranges()
	if err != nil {
		return nil, err
	}
	own, err := ownDatabase(o.pgLink(), w)
	if err != nil {
		return nil, err
	}
	trial, err := o.sources.trial.limits()
	if err != nil {
		return nil, err
	}
	kit := &sourceKit{trial: trial, w: w, loc: secretLocation{dataDir: o.storeDataDir, keyFile: o.sources.keyFile}, hookLoc: secretLocation{dataDir: o.storeDataDir, keyFile: o.sources.webhookKeyFile}, self: self, plain: plain, deny: deny,
		ownDB: own, resolve: systemLookup, rng: kernel.NewSystemRng()}
	if o.sources.inbox != "" {
		if kit.inbox, err = openInboxFolder(o.sources.inbox); err != nil {
			return nil, err
		}
	}
	return kit, nil
}

// ownDatabase are the servers the connection strings of the store name: the write one and the read one.
func ownDatabase(l pgLink, w wiring) ([]pgconn.Endpoint, error) {
	dsn, readDSN, err := l.dsns(w)
	if err != nil {
		return nil, err
	}
	out, err := pgconn.Endpoints(dsn)
	if err != nil || readDSN == "" {
		return out, err
	}
	more, err := pgconn.Endpoints(readDSN)
	return append(out, more...), err
}

func systemLookup(ctx context.Context, host string) ([]netip.Addr, error) {
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// The codes of a run that cannot start for a reason of this assembly. The service names them (ingestsvc), so that the REST routes
// answer each with a code of their own (ADR-0135).
const (
	// codeSourceNotOnServer is a source of an adapter a server does not read yet: the file adapter, whose files a server
	// has no input folder for (D12).
	codeSourceNotOnServer = ingestsvc.CodeSourceNotOnServer
	// codeOwnDatabaseUnresolved is a host of the product's own PostgreSQL that cannot be looked up now, so the run cannot
	// be kept away from it and does not start.
	codeOwnDatabaseUnresolved = ingestsvc.CodeOwnDatabaseUnresolved
)

// runSetupError is why a run cannot start, with the class its record ends with: a definition, a secret or a key the
// person mends is config (ingest.EndConfig), and a name of the product's own database that does not resolve now is
// transient. The text names no secret's value.
type runSetupError struct {
	class ingest.EndClass
	err   error
}

func (e *runSetupError) Error() string { return e.err.Error() }
func (e *runSetupError) Unwrap() error { return e.err }

// EndClass is the class the run ends with; the service of the runs reads it (ingestsvc.ClassOf, ADR-0134).
func (e *runSetupError) EndClass() ingest.EndClass { return e.class }

func configFailure(err error) error { return &runSetupError{class: ingest.EndConfig, err: err} }

// setupClass is the class of a failure to start a run; a failure that says none is the product's.
func setupClass(err error) ingest.EndClass {
	var se *runSetupError
	if errors.As(err, &se) {
		return se.class
	}
	return ingest.EndProduct
}

// dialer is the dialer of one run, on its egress policy: the address the server listens on and every address of its own
// database are this server's own (Self, which holds against every other list, port by port), the operator's ranges are
// added, and a connection without TLS may go to the loopback and the operator's plaintext ranges only. A name of the
// database is looked up for each run; when it cannot be, the run does not start, so that the database is never left open
// to a source.
func (k *sourceKit) dialer(ctx context.Context) (*egress.Dialer, error) {
	var self []netip.AddrPort
	if k.self.IsValid() { // the command line has no address it listens on
		self = append(self, k.self)
	}
	for _, e := range k.ownDB {
		addrs, err := k.endpointAddrs(ctx, e)
		if err != nil {
			return nil, &runSetupError{class: ingest.EndTransient,
				err: kernel.Errorf(codeOwnDatabaseUnresolved, "cannot look up %s, the host of the server's own PostgreSQL, which no source may reach; the run is not started", e.Host)}
		}
		for _, a := range addrs {
			self = append(self, netip.AddrPortFrom(a, e.Port))
		}
	}
	return egress.New(egress.Config{Policy: egress.Policy{Self: self, Deny: k.deny, PlaintextRanges: k.plain}})
}

// endpointAddrs are the addresses a server of the product's database is reached at. One on this machine (a socket,
// localhost, a loopback address, or a name that resolves to one) is every address of this machine at its port.
func (k *sourceKit) endpointAddrs(ctx context.Context, e pgconn.Endpoint) ([]netip.Addr, error) {
	switch {
	case e.Local:
		return []netip.Addr{netip.IPv4Unspecified()}, nil
	case e.Addr.IsValid():
		return []netip.Addr{e.Addr}, nil
	}
	addrs, err := k.resolve(ctx, e.Host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, kernel.Errorf(codeOwnDatabaseUnresolved, "no address")
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if a = a.WithZone("").Unmap(); a.IsLoopback() {
			a = netip.IPv4Unspecified()
		}
		out = append(out, a)
	}
	return out, nil
}

// hostGates is the one set of gates of the server: sources of one host, and their trials, share the protection of the host.
func (k *sourceKit) hostGates() *httpsource.HostGates {
	k.gatesOnce.Do(func() { k.gates = httpsource.NewHostGates() })
	return k.gates
}
