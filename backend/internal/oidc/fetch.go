package oidc

import (
	"context"
	"io"

	"github.com/ysk6506/praxium/backend/internal/egress"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// CodeUnavailable is an error of the provider that is not a refusal of the token: its documents could not be had. The server answers it as
// "cannot tell" (server.unavailable) and never as a bad token, so a person with a good token is not told theirs is bad while the provider is down.
const CodeUnavailable kernel.Code = "oidc_unavailable"

// Fetcher gets a document of the provider: the body of a GET of an absolute address, at most limit bytes of it. It is a port so that the
// composition root hands in the client of the connections of the product (egress), with the rules the operator set for them.
type Fetcher interface {
	Get(ctx context.Context, url string, limit int64) ([]byte, error)
}

// EgressFetcher is the Fetcher over a client of the egress package: it follows no redirect, checks every certificate, goes only where the
// policy of the dialer lets it, and takes only a 200.
type EgressFetcher struct {
	Client *egress.Client
}

// Get implements Fetcher. The errors say what failed and never the address or what came back.
func (f EgressFetcher) Get(ctx context.Context, url string, limit int64) ([]byte, error) {
	resp, err := f.Client.Do(ctx, egress.Request{Method: "GET", URL: url, Header: map[string][]string{"Accept": {"application/json"}}})
	if err != nil {
		return nil, kernel.Wrap(CodeUnavailable, err, "the identity provider cannot be reached")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Status != 200 {
		return nil, kernel.Errorf(CodeUnavailable, "the identity provider answered %d", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, kernel.Wrap(CodeUnavailable, err, "the answer of the identity provider could not be read")
	}
	if int64(len(body)) > limit {
		return nil, kernel.Errorf(CodeUnavailable, "the answer of the identity provider is longer than %d bytes", limit)
	}
	return body, nil
}
