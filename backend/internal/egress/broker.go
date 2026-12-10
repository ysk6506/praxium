package egress

import (
	"context"
	"crypto/tls"
	"net"
	"strings"
)

// Conn is a connection, named here so that the unit that holds the client of a broker need not import net to name it.
type Conn = net.Conn

// DialFunc is how a client of a protocol of its own (a message broker) dials: the same signature as net.Dialer's DialContext, so that the unit that
// holds the client names no type of the network.
type DialFunc = func(ctx context.Context, network, address string) (net.Conn, error)

// ReasonBrokerNotListed is the reason of the refusal of a dial to an address the definition did not list.
const ReasonBrokerNotListed = "the broker is not one the definition lists"

// BrokerDial makes the dial of a message broker (ADR-0231): a connection that goes through this dialer, so that the policy judges every address, and
// then through TLS, whose version is 1.2 or later and whose certificate and host name are always verified (by the authorities in caPEM, or by the system's
// when it is empty; there is no way to turn it off). It dials only the addresses of allowed (host:port, as the definition lists the brokers), because the
// brokers tell a client the addresses of the others and a secret is opened for the listed ones only: an address a broker names that is not listed is
// refused with ReasonBrokerNotListed and no secret goes to it. Every error is an *Error with no address in it.
func (d *Dialer) BrokerDial(caPEM string, allowed []string) (DialFunc, error) {
	if _, err := caPool(caPEM); err != nil {
		return nil, err
	}
	listed := map[string]bool{}
	for _, a := range allowed {
		if host, port, err := net.SplitHostPort(a); err == nil {
			if nh, _, bad := NormalizeHost(host); bad == "" {
				listed[nh+":"+port] = true
			}
		}
	}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, refused("", "the address is not host:port")
		}
		nh, _, bad := NormalizeHost(host)
		if bad != "" {
			return nil, refused("", bad)
		}
		if !listed[nh+":"+port] {
			return nil, refused(nh, ReasonBrokerNotListed)
		}
		raw, err := d.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		cfg, err := brokerTLS(caPEM, strings.Trim(host, "[]"))
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		conn := tls.Client(raw, cfg)
		if err := conn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			if ctx.Err() != nil {
				return nil, &Error{Kind: KindCanceled, Reason: "the connection was canceled", ctxErr: ctx.Err()}
			}
			return nil, &Error{Kind: KindTLS, Reason: "the TLS handshake with the broker failed: its certificate is not trusted or does not match its name, or the port does not speak TLS", Host: nh}
		}
		return conn, nil
	}, nil
}
