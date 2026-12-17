package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"
)

// The commands of ADR-0256 that ask the server what only a person with the right role may: one user and its roles, the rotation of a token of a service
// account, the keys of the receiving webhooks and the raw records of a dataset. Each calls the route of the same name, so what a command does the REST
// call does, with the same answers and refusals.

// adminUser handles the actions of `admin user` that ADR-0256 adds: show, set-roles and enable.
func adminUser(ctx context.Context, c *Client, call adminCall, w io.Writer) (bool, error) {
	switch call.action {
	case "show", "enable":
		if len(call.args) != 1 || strings.HasPrefix(call.args[0], "-") {
			return true, usageError{msg: call.action + " needs one user name"}
		}
		path := "/v1/users/" + url.PathEscape(call.args[0])
		var env *Envelope
		var err error
		if call.action == "show" {
			env, err = c.Get(ctx, path, nil)
		} else {
			env, err = c.Change(ctx, path+":enable", struct{}{})
		}
		if err != nil {
			return true, err
		}
		return true, printOne(w, env, call.asJSON)
	case "set-roles":
		return true, adminSetRoles(ctx, c, call, w)
	}
	return false, nil
}

// adminSetRoles reads the user for its tag and puts the roles of the command on it, with the reason.
func adminSetRoles(ctx context.Context, c *Client, call adminCall, w io.Writer) error {
	fs := adminFlags("admin user set-roles")
	var roles multiFlag
	fs.Var(&roles, "role", "")
	reason := fs.String("reason", "", "")
	positional, err := parseMixed(fs, call.args)
	if err != nil {
		return err
	}
	if len(positional) != 1 || *reason == "" {
		return usageError{msg: "set-roles needs one user name and --reason TEXT (and --role for each role it is to hold)"}
	}
	path := "/v1/users/" + url.PathEscape(positional[0])
	cur, err := c.Get(ctx, path, nil)
	if err != nil {
		return err
	}
	var user struct {
		ETag string `json:"etag"`
	}
	if err := json.Unmarshal(cur.Data, &user); err != nil {
		return transportError{err: err}
	}
	env, err := c.Amend(ctx, path, map[string]any{"roles": append([]string{}, roleList(roles)...), "reason": *reason}, user.ETag)
	if err != nil {
		return err
	}
	return printOne(w, env, call.asJSON)
}

// adminRotateToken rotates a token of a service account: the new token is shown once, the old one stays good for the grace period.
func adminRotateToken(ctx context.Context, c *Client, call adminCall, w io.Writer) error {
	fs := adminFlags("admin account rotate-token")
	token := fs.String("token-id", "", "")
	grace := fs.Int("grace-seconds", -1, "")
	days := fs.Int("expires-in-days", 0, "")
	description := fs.String("description", "", "")
	positional, err := parseMixed(fs, call.args)
	if err != nil {
		return err
	}
	if len(positional) != 1 || *token == "" {
		return usageError{msg: "rotate-token needs one account name and --token-id ID (the id from admin token list, not the token itself)"}
	}
	body := map[string]any{"token_id": *token, "expires_in_days": *days, "description": *description}
	if *grace >= 0 {
		body["grace_seconds"] = *grace
	}
	env, err := c.Change(ctx, "/v1/system-accounts/"+url.PathEscape(positional[0])+":rotate-token", body)
	if err != nil {
		return err
	}
	if err := printOne(w, env, call.asJSON); err != nil {
		return err
	}
	if !call.asJSON {
		_, err = fmt.Fprintln(w, "\nThis is the only time the new token is shown. The old token stops working when its grace period ends (see replaced in --json).")
	}
	return err
}

// runAdminWebhookKey handles `admin webhook-key list|issue|rotate|retire|revoke`.
func runAdminWebhookKey(ctx context.Context, c *Client, call adminCall, w io.Writer) error {
	if call.action == "list" {
		return listWebhookKeys(ctx, c, call, w)
	}
	return adminWebhookKeyChange(ctx, c, call, w)
}

// webhookKeyRequest sends the change an action of `admin webhook-key` stands for to the routes under the source; names are the source and the webhook.
func webhookKeyRequest(ctx context.Context, c *Client, action string, names []string, version int) (*Envelope, error) {
	hook := url.PathEscape(names[1])
	base := "/v1/sources/" + url.PathEscape(names[0]) + "/webhook-keys"
	switch action {
	case "issue":
		return c.Change(ctx, base, map[string]any{"webhook_id": names[1]})
	case "rotate":
		return c.Change(ctx, base+"/"+hook+":rotate", struct{}{})
	case "retire":
		return c.Change(ctx, base+"/"+hook+"/versions/"+strconv.Itoa(version)+":retire", struct{}{})
	case "revoke":
		return revokeWebhookKey(ctx, c, base+"/"+hook)
	}
	return nil, usageError{msg: fmt.Sprintf("admin webhook-key has no %q: list, issue, rotate, retire or revoke", action)}
}

var webhookKeyColumns = []string{"webhook_id", "kind", "proof", "state", "version", "created_at"}

func adminWebhookKeyChange(ctx context.Context, c *Client, call adminCall, w io.Writer) error {
	fs := adminFlags("admin webhook-key " + call.action)
	version := fs.Int("version", 0, "")
	positional, err := parseMixed(fs, call.args)
	if err != nil {
		return err
	}
	if len(positional) != 2 || (call.action == "retire") != (*version > 0) {
		return usageError{msg: call.action + " needs a source id and a webhook id (retire also needs --version N, the others do not take it)"}
	}
	env, err := webhookKeyRequest(ctx, c, call.action, positional, *version)
	if err != nil {
		return err
	}
	if err := printOne(w, env, call.asJSON); err != nil {
		return err
	}
	if !call.asJSON && (call.action == "issue" || call.action == "rotate") {
		_, err = fmt.Fprintln(w, "\nThis is the only time the secret is shown. Give it to the product that calls the webhook.")
	}
	return err
}

// revokeWebhookKey reads the key for its tag and deletes it by that tag.
func revokeWebhookKey(ctx context.Context, c *Client, path string) (*Envelope, error) {
	cur, err := c.Get(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	var key struct {
		ETag string `json:"etag"`
	}
	if err := json.Unmarshal(cur.Data, &key); err != nil {
		return nil, transportError{err: err}
	}
	return c.Remove(ctx, path, key.ETag)
}

// listWebhookKeys prints the webhooks of a source and whether each has a key.
func listWebhookKeys(ctx context.Context, c *Client, call adminCall, w io.Writer) error {
	fs := adminFlags("admin webhook-key list")
	all := fs.Bool("all", false, "")
	positional, err := parseMixed(fs, call.args)
	if err != nil {
		return err
	}
	if len(positional) != 1 {
		return usageError{msg: "list needs one source id"}
	}
	return listAll(ctx, c, listRequest{path: "/v1/sources/" + url.PathEscape(positional[0]) + "/webhook-keys", query: url.Values{}, all: *all, asJSON: call.asJSON, columns: webhookKeyColumns}, w)
}

// runKGRawRecords handles `kg raw-records SOURCE DATASET [--kg main] [--masks] [--limit N] [--all]`.
func runKGRawRecords(ctx context.Context, c *Client, opts options, w io.Writer) error {
	fs, rf := newReadFlags("kg raw-records")
	masks := fs.Bool("masks", false, "")
	positional, err := parseMixed(fs, opts.rest[2:])
	if err != nil {
		return err
	}
	if len(positional) != 2 {
		return usageError{msg: "raw-records needs a source id and a dataset id"}
	}
	path := kgPath(rf.kg) + "/sources/" + url.PathEscape(positional[0]) + "/datasets/" + url.PathEscape(positional[1])
	query := url.Values{}
	if rf.limit > 0 {
		query.Set("limit", strconv.Itoa(rf.limit))
	}
	if *masks {
		return listAll(ctx, c, listRequest{path: path + "/field-masks", query: query, all: rf.all, asJSON: opts.asJSON, columns: []string{"position", "name", "sensitivity", "masked", "reason"}}, w)
	}
	return listRaw(ctx, c, listRequest{path: path + "/raw-records", query: query, all: rf.all, asJSON: opts.asJSON}, w)
}

// listRaw reads the pages of raw records and prints each record on a line: the key, its fate and its values, a masked one as (reason).
func listRaw(ctx context.Context, c *Client, req listRequest, w io.Writer) error {
	path, query, all, asJSON := req.path, req.query, req.all, req.asJSON
	var rows []map[string]any
	for {
		env, err := c.Get(ctx, path, query)
		if err != nil {
			return err
		}
		var page []map[string]any
		if err := json.Unmarshal(env.Data, &page); err != nil {
			return transportError{err: err}
		}
		rows = append(rows, page...)
		next := nextCursor(env.Meta)
		if !all || next == "" {
			break
		}
		query.Set("cursor", next)
	}
	if asJSON {
		return printJSON(w, rows)
	}
	for _, r := range rows {
		var cells []string
		fields, _ := r["fields"].([]any)
		for _, f := range fields {
			m, _ := f.(map[string]any)
			if masked, _ := m["masked"].(bool); masked {
				cells = append(cells, fmt.Sprintf("%v=(%v)", m["name"], m["reason"]))
			} else {
				cells = append(cells, fmt.Sprintf("%v=%v", m["name"], m["value"]))
			}
		}
		if _, err := fmt.Fprintf(w, "%v\t%v\t%v\t%s\n", r["key"], r["fate"], r["declaration"], strings.Join(cells, " ")); err != nil {
			return err
		}
	}
	return nil
}
