package httpapi

import (
	"context"
	"time"
)

// What the routes of the keys of the receiving webhooks need of the service that holds them (ADR-0256). The keys are the secrets a product that calls a
// webhook of a source proves itself with; the service is the one `praxium secret webhook-*` runs, so a key made over REST and a key made by the command are
// the same thing. No method gives a value but Issue and Rotate, once.

// WebhookKeys is the service of the keys of the webhooks.
type WebhookKeys interface {
	// Declared are the webhooks the definition of the source declares, or a *SecretMissing-like not found as a *WebhookSourceMissing.
	Declared(ctx context.Context, source string) ([]DeclaredWebhook, error)
	// Keys are the keys the source's webhooks have, by the id of the webhook. A webhook with no key is not in the map.
	Keys(ctx context.Context, source string) (map[string]WebhookKeyInfo, error)
	// Issue makes the first key of a webhook; the proof is the type of proof its declaration gives (hmac, header_token, basic or url_token).
	Issue(ctx context.Context, source, webhook, proof string) (WebhookKeyIssued, error)
	// Rotate adds a new version, the older ones stay good until they are retired.
	Rotate(ctx context.Context, source, webhook string) (WebhookKeyIssued, error)
	// Retire retires one version.
	Retire(ctx context.Context, source, webhook string, version int) (WebhookKeyInfo, error)
	// Delete removes the key with all its versions.
	Delete(ctx context.Context, source, webhook string) error
}

// DeclaredWebhook is a webhook as the definition of its source declares it.
type DeclaredWebhook struct {
	ID, Kind, Proof, Profile string
}

// WebhookKeyInfo is a key without its value.
type WebhookKeyInfo struct {
	Webhook   string
	Version   int // the newest version in use; 0 when every version is retired
	Versions  []SecretVersion
	CreatedAt time.Time
}

// WebhookKeyIssued is a new version with its value (shown once) and whether the key file of the webhooks was made by this call.
type WebhookKeyIssued struct {
	Info           WebhookKeyInfo
	Value          string
	KeyFileCreated bool
}

// WebhookSourceMissing is a source that no definition has.
type WebhookSourceMissing struct{ ID string }

func (e *WebhookSourceMissing) Error() string { return "no source " + e.ID }
