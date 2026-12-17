package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/cli"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// applyOverServer sends what a file of organization properties says to a server as one proposal (the batch route of the type overlays, which gives the new
// properties their numbers): an overlay of the file is created or replaced, and a stored overlay the file leaves out is removed, as a direct apply does it, each with the
// grade and the approvals of its own. The file is read and checked first, as "model check" does, and the server checks every overlay of it (:validate) before anything
// is sent, so that a file the server refuses sends nothing. The removals go first, so that a removal that is refused stops the command before any other proposal is made;
// the changes are one batch (POST /v1/type-overlays:batch, ADR-0254): one proposal, one approval and one new set, and an apply run again sends what is not stored yet and no more.
func applyOverServer(f modelFlags, out io.Writer, w wiring) error {
	data, err := readModelFile(w, f.file)
	if err != nil {
		return err
	}
	st, err := standardState(w.deps)
	if err != nil {
		return err
	}
	if _, err := model.ParseOrgModelFile(data, st.base); err != nil {
		return err
	}
	var file struct {
		Overlays []json.RawMessage `json:"overlays"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return kernel.Wrap(kernel.CodeInvalidValue, err, "the file is not valid")
	}
	c, err := serverClient(w, f.server)
	if err != nil {
		return err
	}
	ctx := context.Background()
	if err := validateOverlays(ctx, c, file.Overlays, out); err != nil {
		return err
	}
	gone, err := leftOutOverlays(ctx, c, st.base, file.Overlays)
	if err != nil {
		return err
	}
	changes := make([]map[string]any, 0, len(gone)+len(file.Overlays))
	for _, g := range gone {
		changes = append(changes, map[string]any{"op": "remove", "target": g.target(), "if_match": g.ETag})
	}
	for _, raw := range inTargetOrder(st.base, file.Overlays) {
		change, err := overlayChange(ctx, c, st.base, raw)
		if err != nil {
			return err
		}
		changes = append(changes, change)
	}
	if len(changes) == 0 {
		fmt.Fprintln(out, "nothing to send: the file has no overlay and the server holds none")
		return nil
	}
	answer, err := c.Change(ctx, "/v1/type-overlays:batch", map[string]any{"title": "model apply: " + strconv.Itoa(len(changes)) + " overlay changes", "changes": changes})
	if err != nil {
		return err
	}
	var p serverProposal
	if err := json.Unmarshal(answer.Data, &p); err != nil || p.ID == "" {
		fmt.Fprintln(out, "the overlays: nothing changed, or stored at once")
		return nil
	}
	p.say(out, "the overlays of the file (one proposal)")
	return nil
}

// inTargetOrder puts the overlays in the order of the ids of their targets, which is the order a direct apply gives the numbers of new properties in, so that the same
// file gives the same numbers when it goes through a server.
func inTargetOrder(base model.Definitions, overlays []json.RawMessage) []json.RawMessage {
	ids := make(map[int]string, len(overlays))
	order := make([]int, len(overlays))
	for i, raw := range overlays {
		var entry model.OrgModelOverlay
		_ = json.Unmarshal(raw, &entry)
		ids[i], _ = fileOverlayTarget(base, entry)
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return ids[order[a]] < ids[order[b]] })
	out := make([]json.RawMessage, len(overlays))
	for i, at := range order {
		out[i] = overlays[at]
	}
	return out
}

// storedOverlay is an overlay the server holds: the id of its item (ov. and the id of its target) and the tag of its revision.
type storedOverlay struct {
	ItemID string `json:"item_id"`
	ETag   string `json:"etag"`
}

// target is the id of the type or trait the overlay is of, which names it in the routes.
func (o storedOverlay) target() string { return strings.TrimPrefix(o.ItemID, "ov.") }

// validateOverlays has the server check every overlay of the file against what it holds, and says every problem found; nothing is stored by it.
func validateOverlays(ctx context.Context, c *cli.Client, overlays []json.RawMessage, out io.Writer) error {
	refused := 0
	for _, raw := range overlays {
		answer, err := c.Post(ctx, "/v1/type-overlays:validate", raw)
		if err != nil {
			return err
		}
		var v struct {
			Valid    bool `json:"valid"`
			Problems []struct {
				Pointer string `json:"pointer"`
				Message string `json:"message"`
			} `json:"problems"`
		}
		if err := json.Unmarshal(answer.Data, &v); err != nil {
			return kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
		}
		if !v.Valid {
			refused++
		}
		for _, p := range v.Problems {
			fmt.Fprintf(out, "refused by the server: %s %s\n", p.Pointer, p.Message)
		}
	}
	if refused > 0 {
		return kernel.Errorf(kernel.CodeInvalidValue, "nothing was sent: the server refuses %d of the overlays of the file", refused)
	}
	return nil
}

// leftOutOverlays are the overlays the server holds that the file leaves out: the file says the whole state, so they are to be removed.
func leftOutOverlays(ctx context.Context, c *cli.Client, base model.Definitions, overlays []json.RawMessage) ([]storedOverlay, error) {
	wanted := map[string]bool{}
	for _, raw := range overlays {
		var entry model.OrgModelOverlay
		if err := json.Unmarshal(raw, &entry); err != nil {
			return nil, kernel.Wrap(kernel.CodeInvalidValue, err, "the file is not valid")
		}
		id, _ := fileOverlayTarget(base, entry)
		wanted[id] = true
	}
	var gone []storedOverlay
	query := url.Values{"limit": {"100"}}
	for {
		page, err := c.Get(ctx, "/v1/type-overlays", query)
		if err != nil {
			return nil, err
		}
		var rows []storedOverlay
		if err := json.Unmarshal(page.Data, &rows); err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
		}
		for _, r := range rows {
			if !wanted[r.target()] {
				gone = append(gone, r)
			}
		}
		done, _ := page.Meta["result_complete"].(map[string]any)
		next, _ := done["next_cursor"].(string)
		if next == "" {
			return gone, nil
		}
		query.Set("cursor", next)
	}
}

// fileOverlayTarget is the id of the target an overlay of the file names, and its name.
func fileOverlayTarget(base model.Definitions, entry model.OrgModelOverlay) (id, name string) {
	if entry.Trait != "" {
		for _, t := range base.Traits {
			if t.Name == entry.Trait {
				return t.ID.String(), t.Name
			}
		}
		return "", entry.Trait
	}
	for _, t := range base.ObjectTypes {
		if t.Name == entry.Type {
			return t.ID.String(), t.Name
		}
	}
	return "", entry.Type
}

// overlayChange is the change of the batch that puts the overlay of a target: with the tag of the overlay the server holds, or with none when it holds none.
func overlayChange(ctx context.Context, c *cli.Client, base model.Definitions, raw json.RawMessage) (map[string]any, error) {
	var entry model.OrgModelOverlay
	if err := json.Unmarshal(raw, &entry); err != nil {
		return nil, kernel.Wrap(kernel.CodeInvalidValue, err, "the file is not valid")
	}
	id, name := fileOverlayTarget(base, entry)
	if id == "" {
		return nil, kernel.Errorf(kernel.CodeInvalidValue, "the file names %q, which the model has no type or trait of", name)
	}
	change := map[string]any{"op": "put", "target": id, "document": raw}
	have, err := c.Get(ctx, "/v1/type-overlays/"+id, nil)
	switch {
	case err == nil:
		var it struct {
			ETag string `json:"etag"`
		}
		if err := json.Unmarshal(have.Data, &it); err != nil {
			return nil, kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
		}
		change["if_match"] = it.ETag
	case !notFound(err):
		return nil, err
	}
	return change, nil
}
