package main

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The keys of the receiving webhooks of a server (ADR-0256): the routes under /v1/sources/{id}/webhook-keys are the transport of hookOps, the service that
// `praxium secret webhook-*` runs, joined to the definitions of the sources, which say which webhooks a source has and with what proof each is called.
// Like the secrets, the server holds no lock of the data folder: each call takes it for its own length.

// hookDesk is the service of the routes of the keys of the webhooks (httpapi.WebhookKeys).
type hookDesk struct {
	ops   hookOps
	items *itemsDesk
	// mu keeps two changes of this server from meeting at the lock of the folder.
	mu sync.Mutex
}

var _ httpapi.WebhookKeys = (*hookDesk)(nil)

func newHookDesk(w wiring, loc secretLocation, items *itemsDesk) *hookDesk {
	return &hookDesk{ops: hookOps{w: w, loc: loc}, items: items}
}

// Declared implements httpapi.WebhookKeys: the webhooks of the source in the definitions of the head.
func (d *hookDesk) Declared(ctx context.Context, source string) ([]httpapi.DeclaredWebhook, error) {
	list, err := d.items.Items(ctx)
	if err != nil {
		return nil, err
	}
	for _, it := range list.Items {
		if it.Kind != "source" || it.Name != source {
			continue
		}
		detail, err := d.items.Item(ctx, it.ItemID)
		if err != nil {
			return nil, err
		}
		var doc struct {
			Webhooks []ingest.Webhook `json:"webhooks"`
		}
		if err := json.Unmarshal(detail.Body, &doc); err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, "the definition of the source cannot be read")
		}
		out := make([]httpapi.DeclaredWebhook, 0, len(doc.Webhooks))
		for _, w := range doc.Webhooks {
			out = append(out, httpapi.DeclaredWebhook{ID: w.ID, Kind: w.Kind, Proof: w.Auth.Type, Profile: w.Auth.Profile})
		}
		return out, nil
	}
	return nil, &httpapi.WebhookSourceMissing{ID: source}
}

// Keys implements httpapi.WebhookKeys.
func (d *hookDesk) Keys(ctx context.Context, source string) (map[string]httpapi.WebhookKeyInfo, error) {
	declared, err := d.Declared(ctx, source)
	if err != nil {
		return nil, err
	}
	metas, err := d.ops.Metas(ctx)
	if err != nil {
		return nil, unavailable(err)
	}
	out := map[string]httpapi.WebhookKeyInfo{}
	for _, w := range declared {
		if m, ok := metas[secrets.SecretIDFor(source, w.ID)]; ok {
			out[w.ID] = hookInfoOf(w.ID, m)
		}
	}
	return out, nil
}

func hookInfoOf(webhook string, m secrets.Meta) httpapi.WebhookKeyInfo {
	info := secretInfoOf(m)
	return httpapi.WebhookKeyInfo{Webhook: webhook, Version: info.Version, Versions: info.Versions, CreatedAt: info.CreatedAt}
}

// hookRefused turns an error of the webhook keys into the refusals of the routes.
func hookRefused(err error, source, webhook string, version int) error {
	switch kernel.CodeOf(err) {
	case kernel.CodeConflict:
		if version > 0 {
			return &httpapi.SecretRetired{ID: source + "/" + webhook, Version: version}
		}
		return &httpapi.SecretExists{ID: source + "/" + webhook}
	case kernel.CodeNotFound:
		return &httpapi.SecretMissing{ID: source + "/" + webhook, Version: version}
	case kernel.CodeInvalidValue:
		return &httpapi.SecretInvalid{Pointer: "", Reason: "invalid_value"}
	case secrets.CodeWebhookKeyMissing, secrets.CodeMasterKeyInvalid, secrets.CodeMasterKeyMismatch:
		return &httpapi.SecretUnavailable{Reason: "the webhook key file is not there or does not fit the keys of the webhooks"}
	}
	return unavailable(err)
}

func issuedOf(webhook string, i hookIssue) httpapi.WebhookKeyIssued {
	return httpapi.WebhookKeyIssued{Info: hookInfoOf(webhook, i.Meta), Value: i.Value, KeyFileCreated: i.KeyMade != ""}
}

// Issue implements httpapi.WebhookKeys.
func (d *hookDesk) Issue(ctx context.Context, source, webhook, proof string) (httpapi.WebhookKeyIssued, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i, err := d.ops.Issue(ctx, source, webhook, proof)
	if err != nil {
		return httpapi.WebhookKeyIssued{}, hookRefused(err, source, webhook, 0)
	}
	return issuedOf(webhook, i), nil
}

// Rotate implements httpapi.WebhookKeys.
func (d *hookDesk) Rotate(ctx context.Context, source, webhook string) (httpapi.WebhookKeyIssued, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	i, err := d.ops.Rotate(ctx, source, webhook)
	if err != nil {
		return httpapi.WebhookKeyIssued{}, hookRefused(err, source, webhook, 0)
	}
	return issuedOf(webhook, i), nil
}

// Retire implements httpapi.WebhookKeys.
func (d *hookDesk) Retire(ctx context.Context, source, webhook string, version int) (httpapi.WebhookKeyInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	m, err := d.ops.Retire(ctx, source, webhook, version)
	if err != nil {
		return httpapi.WebhookKeyInfo{}, hookRefused(err, source, webhook, version)
	}
	return hookInfoOf(webhook, m), nil
}

// Delete implements httpapi.WebhookKeys.
func (d *hookDesk) Delete(ctx context.Context, source, webhook string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ops.Delete(ctx, source, webhook); err != nil {
		return hookRefused(err, source, webhook, 0)
	}
	return nil
}
