package main

import (
	"context"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/devauth"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/pgconn"
	"github.com/ysk6506/praxium/backend/internal/pgingest"
)

// pgLink is how a command reaches the product's own PostgreSQL: the files that hold the connection strings, the sizes of
// the pools (ADR-0084) and whether the rule of production on TLS holds (ADR-0064). The store of the KGs (openPostgres)
// and the record of the runs of the sources (openIngestStore, ADR-0133) read it the same way, so the two follow one rule.
type pgLink struct {
	dsnFile, readDSNFile                        string
	writeConns, readConns, queryConns, newConns int
	// tcp are the settings of the sockets (keepalive, TCP_USER_TIMEOUT); the zero value takes the defaults, so a command that gives none has them too (ADR-0247).
	tcp tcpSettings
	// production says that a link to another machine has to check the server's certificate unless allowUnverifiedTLS.
	production, allowUnverifiedTLS bool
}

// pgLink is the link the flags of the PostgreSQL store give.
func (o serveOptions) pgLink() pgLink {
	return pgLink{dsnFile: o.storeDSNFile, readDSNFile: o.storeReadDSNFile, writeConns: o.storeWriteConns, readConns: o.storeReadConns,
		queryConns: o.storeQueryConns, newConns: o.storeNewConns, tcp: o.storeTCP,
		production: strings.ToLower(strings.TrimSpace(o.mode)) == devauth.ModeProduction, allowUnverifiedTLS: o.allowUnverifiedDBTLS}
}

// dsns reads the connection strings. They are secrets: no message here carries them.
func (l pgLink) dsns(d wiring) (dsn, readDSN string, err error) {
	raw, err := d.env.ReadFile(l.dsnFile)
	if err != nil {
		return "", "", kernel.Wrap(kernel.CodeInvalidValue, err, "cannot read the DSN file")
	}
	if l.readDSNFile == "" {
		return strings.TrimSpace(string(raw)), "", nil
	}
	readRaw, err := d.env.ReadFile(l.readDSNFile)
	if err != nil {
		return "", "", kernel.Wrap(kernel.CodeInvalidValue, err, "cannot read the read DSN file")
	}
	return strings.TrimSpace(string(raw)), strings.TrimSpace(string(readRaw)), nil
}

// tlsState says how the connection strings protect the link: the weaker of the two. ok is false when there is nothing to
// judge because a file cannot be read (the opening of the store says that in the same words a moment later).
func (l pgLink) tlsState(d wiring) (st pgconn.TLSState, ok bool, err error) {
	raw, err := d.env.ReadFile(l.dsnFile)
	if err != nil {
		return st, false, nil
	}
	st, err = pgconn.InspectTLS(strings.TrimSpace(string(raw)))
	if err != nil || l.readDSNFile == "" {
		return st, err == nil, err
	}
	readRaw, rerr := d.env.ReadFile(l.readDSNFile)
	if rerr != nil {
		return st, true, nil
	}
	rt, err := pgconn.InspectTLS(strings.TrimSpace(string(readRaw)))
	if err != nil {
		return st, false, err
	}
	// The link is as weak as the weaker of the two: a remote read server that does not check the certificate counts.
	if st.Acceptable() && !rt.Acceptable() {
		return rt, true, nil
	}
	return st, true, nil
}

// openIngestStore opens the record of the runs of the sources (adapter.pgingest) on its own pools, made by the rules of the
// store of the KGs: the same connection strings, pool sizes, limit on new connections, version gate, migrations, refusal of
// the driver's environment variables, and, in production, the same refusal of a link to another machine that does not
// check the server (ADR-0133). The function it returns closes the pools.
func openIngestStore(ctx context.Context, l pgLink, d wiring, part connPart) (*pgingest.Store, func() error, error) {
	pool, err := openPool(ctx, l, d, part)
	if err != nil {
		return nil, nil, err
	}
	return pgingest.New(pool), pool.Close, nil
}

// openPool opens the pools of the product's PostgreSQL by the rules above. The pool of the saved queries and the executor is one more of them
// (ADR-0186): it takes the share of the query pool that -store-query-conns gives.
func openPool(ctx context.Context, l pgLink, d wiring, part connPart) (*pgconn.Pool, error) {
	if l.production {
		st, ok, err := l.tlsState(d)
		if err := refuseUnverifiedDB(st, ok, err, l.allowUnverifiedTLS); err != nil {
			return nil, err
		}
	}
	dsn, readDSN, err := l.dsns(d)
	if err != nil {
		return nil, err
	}
	size := d.pools.sizeFor(part, flagSize(l.writeConns, l.readConns, l.queryConns))
	pool, err := pgconn.Open(ctx, pgconn.Config{DSN: dsn, ReadDSN: readDSN, MaxOpenConns: size.write, ReadConns: size.read,
		QueryConns: size.query, AuditConns: size.audit, NewConnsPerSecond: l.newConns, Dialer: l.tcp.dialer()})
	if err != nil {
		return nil, err
	}
	d.pools.opened(part, size)
	return pool, nil
}
