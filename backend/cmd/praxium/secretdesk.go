package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/ysk6506/praxium/backend/internal/filejournal"
	"github.com/ysk6506/praxium/backend/internal/httpapi"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/secrets"
)

// The secrets of the sources of a server (REQ-475): the routes of the secrets are the transport of this service, which puts a secret in,
// gives it a version, retires a version, binds it and deletes it as `praxium secret` does, over the same store and with the same rules.
// The server holds no lock of the data folder, so each change takes it for its own length, as the commands do. A value is only ever in
// the request and in the store: nothing here logs a request, and an error of the store is turned into a reason before it is told.

// secretDesk is the service of the routes of the secrets (httpapi.SecretAdmin).
type secretDesk struct {
	w   wiring
	loc secretLocation
	// items tells which sources refer to which secret.
	items *itemsDesk
	// mu keeps two changes of this server from meeting at the lock of the folder.
	mu sync.Mutex
}

var (
	_ httpapi.SecretAdmin     = (*secretDesk)(nil)
	_ httpapi.SecretReferrers = (*secretDesk)(nil)
)

func newSecretDesk(w wiring, loc secretLocation, items *itemsDesk) *secretDesk {
	return &secretDesk{w: w, loc: loc, items: items}
}

// store opens the secret store for what the call does, and tells why it cannot as the routes say it.
func (d *secretDesk) store(access secretAccess) (*secretStore, error) {
	st, err := openSecretStore(d.w, d.loc, access)
	if err != nil {
		return nil, unavailable(err)
	}
	return st, nil
}

// unavailable turns an error of the store that is not the caller's into a reason of the routes: the folder is held by another praxium, or
// the key is not there or does not fit. Anything else is the server's and is told as such.
func unavailable(err error) error {
	switch kernel.CodeOf(err) {
	case filejournal.CodeLocked:
		return &httpapi.SecretUnavailable{Reason: "the data folder is in use by another praxium command; try again in a moment"}
	case secrets.CodeMasterKeyMissing, secrets.CodeMasterKeyInvalid, secrets.CodeMasterKeyMismatch:
		return &httpapi.SecretUnavailable{Reason: "the master key of the secret store is not there or does not fit the secrets"}
	}
	return err
}

// refused turns an error of the secret service into the refusals of the routes.
func refused(err error, id string, version int) error {
	switch kernel.CodeOf(err) {
	case kernel.CodeNotFound:
		return &httpapi.SecretMissing{ID: id, Version: version}
	case kernel.CodeInvalidValue:
		return &httpapi.SecretInvalid{Pointer: "", Reason: "invalid_value"}
	}
	return unavailable(err)
}

func secretInfoOf(m secrets.Meta) httpapi.SecretInfo {
	out := httpapi.SecretInfo{ID: m.ID, Kind: string(m.Kind), FieldNames: m.FieldNames, Version: m.Version, CreatedAt: m.CreatedAt, Scope: m.Scope}
	for _, v := range m.Versions {
		sv := httpapi.SecretVersion{Version: v.Version, CreatedAt: v.CreatedAt}
		if v.RetiredAt != nil {
			sv.RetiredAt = *v.RetiredAt
		}
		out.Versions = append(out.Versions, sv)
	}
	for _, h := range m.AllowedHosts {
		out.AllowedHosts = append(out.AllowedHosts, httpapi.SecretHost{Host: h.Host, Port: h.Port})
	}
	return out
}

// List implements httpapi.SecretAdmin: the secrets of the sources; those of the receiving webhooks are managed with their webhooks.
func (d *secretDesk) List(ctx context.Context) ([]httpapi.SecretInfo, error) {
	st, err := d.store(secretRead)
	if err != nil {
		return nil, err
	}
	defer st.Close()
	all, err := st.svc.Describer().List(ctx)
	if err != nil {
		return nil, refused(err, "", 0)
	}
	out := make([]httpapi.SecretInfo, 0, len(all))
	for _, m := range all {
		if !secrets.IsReceiveOnly(m.Kind) {
			out = append(out, secretInfoOf(m))
		}
	}
	return out, nil
}

// Get implements httpapi.SecretAdmin.
func (d *secretDesk) Get(ctx context.Context, id string) (httpapi.SecretInfo, error) {
	st, err := d.store(secretRead)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	defer st.Close()
	return getOf(ctx, st, id)
}

func getOf(ctx context.Context, st *secretStore, id string) (httpapi.SecretInfo, error) {
	m, err := st.svc.Describer().Get(ctx, id)
	if err != nil {
		return httpapi.SecretInfo{}, refused(err, id, 0)
	}
	if secrets.IsReceiveOnly(m.Kind) {
		return httpapi.SecretInfo{}, &httpapi.SecretMissing{ID: id}
	}
	return secretInfoOf(m), nil
}

// checkValues says which field of a new secret is wrong, by the pointer of the body: a kind this store does not know, a field it does not
// have, a field that is not given or is empty. It never repeats a value.
func checkValues(kind secrets.Kind, values map[string]string, at string) error {
	names, ok := secrets.FieldNames(kind)
	if !ok {
		return &httpapi.SecretInvalid{Pointer: "/kind", Reason: "unknown_kind"}
	}
	for name := range values {
		if !slices.Contains(names, name) {
			return &httpapi.SecretInvalid{Pointer: at + "/" + name, Reason: "unknown_field"}
		}
	}
	for _, name := range names {
		if values[name] == "" {
			return &httpapi.SecretInvalid{Pointer: at + "/" + name, Reason: "value_required"}
		}
	}
	return nil
}

func hostsOf(in []httpapi.SecretHost) []secrets.Address {
	out := make([]secrets.Address, 0, len(in))
	for _, h := range in {
		out = append(out, secrets.Address{Host: h.Host, Port: h.Port})
	}
	return out
}

// Create implements httpapi.SecretAdmin.
func (d *secretDesk) Create(ctx context.Context, in httpapi.SecretCreate) (httpapi.SecretInfo, error) {
	if err := secrets.ValidateID(in.ID); err != nil {
		return httpapi.SecretInfo{}, &httpapi.SecretInvalid{Pointer: "/id", Reason: "invalid_id"}
	}
	if err := checkValues(secrets.Kind(in.Kind), in.Fields, "/fields"); err != nil {
		return httpapi.SecretInfo{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st, err := d.store(secretCreate)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	defer st.Close()
	m, err := st.svc.Writer().Create(ctx, secrets.CreateInput{ID: in.ID, Kind: secrets.Kind(in.Kind), Fields: secrets.NewFields(in.Fields), Scope: in.Scope, AllowedHosts: hostsOf(in.AllowedHosts)})
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeConflict {
			return httpapi.SecretInfo{}, &httpapi.SecretExists{ID: in.ID}
		}
		return httpapi.SecretInfo{}, refusedAt(err, in.ID)
	}
	return secretInfoOf(m), nil
}

// refusedAt is refused for a create, where a value that the store judges wrong is in the scope or the addresses (the fields were checked).
func refusedAt(err error, id string) error {
	if kernel.CodeOf(err) == kernel.CodeInvalidValue {
		return &httpapi.SecretInvalid{Pointer: "/scope", Reason: "invalid_scope_or_address"}
	}
	return refused(err, id, 0)
}

// AddVersion implements httpapi.SecretAdmin.
func (d *secretDesk) AddVersion(ctx context.Context, id string, fields map[string]string, current int) (httpapi.SecretInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, err := d.store(secretChange)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	defer st.Close()
	have, err := getOf(ctx, st, id)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	if err := checkValues(secrets.Kind(have.Kind), fields, "/fields"); err != nil {
		return httpapi.SecretInfo{}, err
	}
	if current > 0 && have.Version != current {
		return httpapi.SecretInfo{}, &httpapi.SecretStale{ID: id, Current: have.Version}
	}
	m, err := st.svc.Writer().AddVersion(ctx, id, secrets.NewFields(fields))
	if err != nil {
		return httpapi.SecretInfo{}, refused(err, id, 0)
	}
	return secretInfoOf(m), nil
}

// RetireVersion implements httpapi.SecretAdmin: the unit of retiring is the version, and the last version that is in use of a secret that
// a source refers to is not retired (that source would stop reading).
func (d *secretDesk) RetireVersion(ctx context.Context, id string, version int) (httpapi.SecretInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, err := d.store(secretChange)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	defer st.Close()
	have, err := getOf(ctx, st, id)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	if err := d.mayRetire(ctx, have, version); err != nil {
		return httpapi.SecretInfo{}, err
	}
	m, err := st.svc.Writer().RetireVersion(ctx, id, version)
	if err != nil {
		if kernel.CodeOf(err) == kernel.CodeConflict {
			return httpapi.SecretInfo{}, &httpapi.SecretRetired{ID: id, Version: version}
		}
		return httpapi.SecretInfo{}, refused(err, id, version)
	}
	return secretInfoOf(m), nil
}

// mayRetire says why a version may not be retired: it is not there, it is retired already, or it is the last one in use of a secret that a
// source refers to.
func (d *secretDesk) mayRetire(ctx context.Context, have httpapi.SecretInfo, version int) error {
	id := have.ID
	live, found := 0, false
	for _, v := range have.Versions {
		if v.Version == version {
			found = true
			if !v.RetiredAt.IsZero() {
				return &httpapi.SecretRetired{ID: id, Version: version}
			}
		} else if v.RetiredAt.IsZero() {
			live++
		}
	}
	if !found {
		return &httpapi.SecretMissing{ID: id, Version: version}
	}
	if live > 0 {
		return nil
	}
	refs, err := d.referencedBy(ctx, id)
	if err != nil {
		return err
	}
	if len(refs) > 0 {
		return &httpapi.SecretReferenced{ID: id, Sources: refs}
	}
	return nil
}

// Change implements httpapi.SecretAdmin.
func (d *secretDesk) Change(ctx context.Context, id string, c httpapi.SecretChange) (httpapi.SecretInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, err := d.store(secretChange)
	if err != nil {
		return httpapi.SecretInfo{}, err
	}
	defer st.Close()
	if _, err := getOf(ctx, st, id); err != nil {
		return httpapi.SecretInfo{}, err
	}
	var m secrets.Meta
	if c.Scope != nil {
		if m, err = st.svc.Writer().SetScope(ctx, id, *c.Scope); err != nil {
			return httpapi.SecretInfo{}, &httpapi.SecretInvalid{Pointer: "/scope", Reason: reasonOf(err)}
		}
	}
	if c.AllowedHosts != nil {
		if m, err = st.svc.Writer().SetAllowedHosts(ctx, id, hostsOf(*c.AllowedHosts)); err != nil {
			return httpapi.SecretInfo{}, &httpapi.SecretInvalid{Pointer: "/allowed_hosts", Reason: reasonOf(err)}
		}
	}
	return secretInfoOf(m), nil
}

// reasonOf is the closed word for why the store refused a change of the scope or the addresses.
func reasonOf(err error) string {
	if kernel.CodeOf(err) == kernel.CodeInvalidValue {
		return "invalid_value"
	}
	return "not_stored"
}

// Delete implements httpapi.SecretAdmin.
func (d *secretDesk) Delete(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	st, err := d.store(secretDelete)
	if err != nil {
		return err
	}
	defer st.Close()
	if _, err := getOf(ctx, st, id); err != nil {
		return err
	}
	if refs, err := d.referencedBy(ctx, id); err != nil {
		return err
	} else if len(refs) > 0 {
		return &httpapi.SecretReferenced{ID: id, Sources: refs}
	}
	if err := st.svc.Writer().Delete(ctx, id); err != nil {
		return refused(err, id, 0)
	}
	return nil
}

// Referrers implements httpapi.SecretReferrers: the sources that refer to the secret, which the stop of a leaked secret holds (ADR-0194 10).
func (d *secretDesk) Referrers(ctx context.Context, id string) ([]string, error) {
	return d.referencedBy(ctx, id)
}

// referencedBy are the ids of the sources of the head of the definitions that refer to the secret, sorted.
func (d *secretDesk) referencedBy(ctx context.Context, id string) ([]string, error) {
	if d.items == nil {
		return nil, nil
	}
	_, items, err := d.items.head(ctx)
	if err != nil {
		return nil, errors.Join(&httpapi.SecretUnavailable{Reason: "the definitions cannot be read now, so it cannot be told which sources refer to the secret"}, err)
	}
	var out []string
	for _, it := range items {
		if it.Kind != ingest.ItemKindSource {
			continue
		}
		src, err := ingest.ParseAdapterSource(bytes.NewReader(it.Body))
		if err == nil && slices.Contains(secretIDsOf(src), id) {
			out = append(out, src.ID)
		}
	}
	slices.Sort(out)
	return out, nil
}

// secretIDsOf are the secrets a source refers to: the account of a database, the credential of an HTTP sign-in.
func secretIDsOf(src ingest.Source) []string {
	c := src.Connection
	if c == nil {
		return nil
	}
	var out []string
	if c.Credential != nil && c.Credential.SecretID != "" {
		out = append(out, c.Credential.SecretID)
	}
	if c.Auth != nil && c.Auth.Credential != nil && c.Auth.Credential.SecretID != "" {
		out = append(out, c.Auth.Credential.SecretID)
	}
	return out
}
