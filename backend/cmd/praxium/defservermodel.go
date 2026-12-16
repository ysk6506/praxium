package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/ysk6506/praxium/backend/internal/cli"
	"github.com/ysk6506/praxium/backend/internal/kernel"
	"github.com/ysk6506/praxium/backend/internal/model"
)

// applyOverServer sends the overlays of a file of organization properties to a server, one proposal for each target (the route of the type overlays, which gives the
// new properties their numbers). The file is read and checked first, as "model check" does, so that a file that is wrong sends nothing. A target the file leaves
// out is not removed through a server: that is a DELETE of its overlay, which is a proposal of its own.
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
	for _, raw := range file.Overlays {
		if err := sendOverlay(context.Background(), c, st.base, raw, out); err != nil {
			return err
		}
	}
	fmt.Fprintln(out, "an overlay that the file leaves out is not removed through a server; DELETE /v1/type-overlays/{target_id} proposes its removal")
	return nil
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

// sendOverlay creates the overlay of a target, or replaces the one the server holds by its tag, and says what became of the proposal.
func sendOverlay(ctx context.Context, c *cli.Client, base model.Definitions, raw json.RawMessage, out io.Writer) error {
	var entry model.OrgModelOverlay
	if err := json.Unmarshal(raw, &entry); err != nil {
		return kernel.Wrap(kernel.CodeInvalidValue, err, "the file is not valid")
	}
	id, name := fileOverlayTarget(base, entry)
	if id == "" {
		return kernel.Errorf(kernel.CodeInvalidValue, "the file names %q, which the model has no type or trait of", name)
	}
	have, err := c.Get(ctx, "/v1/type-overlays/"+id, nil)
	var answer *cli.Envelope
	switch {
	case err == nil:
		var it struct {
			ETag string `json:"etag"`
		}
		if err := json.Unmarshal(have.Data, &it); err != nil {
			return kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
		}
		answer, err = c.Replace(ctx, "/v1/type-overlays/"+id, raw, it.ETag)
		if err != nil {
			return err
		}
	case notFound(err):
		if answer, err = c.Change(ctx, "/v1/type-overlays", raw); err != nil {
			return err
		}
	default:
		return err
	}
	var p serverProposal
	if err := json.Unmarshal(answer.Data, &p); err != nil || p.ID == "" {
		fmt.Fprintf(out, "%s: nothing changed, or stored at once\n", name)
		return nil
	}
	p.say(out, name)
	return nil
}
