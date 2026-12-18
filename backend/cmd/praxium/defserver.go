package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ysk6506/praxium/backend/internal/cli"
	"github.com/ysk6506/praxium/backend/internal/definitions"
	"github.com/ysk6506/praxium/backend/internal/ingest"
	"github.com/ysk6506/praxium/backend/internal/kernel"
)

// The commands that change the definitions through a server (ADR-0252): "ingest import" and "model apply" with a server named and no data folder send what they
// read as a proposal over REST, so that it is graded, approved by the people the grade asks for and merged by the server, as every other change is. A command that
// names a data folder writes the folder itself (the offline way, and the first install, where there is no server and no one to approve); it says so, and the
// definitions auditor records the write.

// serverNamed tells whether the command line, the environment or a config file names a server.
func serverNamed(w wiring, f serverFlags) bool {
	if f.endpoint != "" || f.config != "" {
		return true
	}
	if w.env.Lookup == nil {
		return false
	}
	for _, name := range []string{cli.EnvEndpoint, cli.EnvConfig} {
		if v, ok := w.env.Lookup(name); ok && v != "" {
			return true
		}
	}
	return false
}

// directWriteNote is said by a command that writes the data folder itself.
const directWriteNote = "note: this wrote the data folder directly, without the risk grade and the approval a server asks of a change; it is for the first install and for a " +
	"machine with no server. With a server, leave out -data-dir and name it (-endpoint, PRAXIUM_ENDPOINT or -config): the change then goes there as a proposal"

// serverProposal is what the server says of a proposal.
type serverProposal struct {
	ID        string `json:"proposal_id"`
	State     string `json:"state"`
	RiskGrade string `json:"risk_grade"`
	Risk      *struct {
		Grade string `json:"grade"`
		// the proposals of the branch routes carry what is still needed in their risk, the answers of the routes of the type overlays at the top
		Needs *approvalNeeds `json:"approval_requirements"`
	} `json:"risk"`
	Needs *approvalNeeds `json:"approval_requirements"`
	// Already is true when the server had this very change open from the same author: the proposal is that one and nothing new was opened.
	Already bool `json:"already_proposed"`
	// Blockers and Conflicts are what stops the merge: a conflict of the class "result" is a check of the set the proposal would make that failed (blocker check_failed).
	Blockers  []string `json:"blockers"`
	Conflicts []struct {
		Class   string `json:"class"`
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"conflicts"`
}

// failedChecks are the checks of the set the proposal would make that failed, each as its code and its words: a proposal with one of them can be approved by no one,
// since the merge refuses it.
func (p serverProposal) failedChecks() []string {
	var out []string
	for _, c := range p.Conflicts {
		if c.Class == "result" {
			out = append(out, c.Code+": "+c.Message)
		}
	}
	return out
}

// approvalNeeds is what a proposal still lacks to be approved, in the words of the server.
type approvalNeeds struct {
	Missing []struct {
		Message string `json:"message"`
	} `json:"missing"`
}

// needs is what the proposal still lacks, wherever the answer carries it.
func (p serverProposal) needs() *approvalNeeds {
	if p.Needs != nil {
		return p.Needs
	}
	if p.Risk != nil {
		return p.Risk.Needs
	}
	return nil
}

func (p serverProposal) grade() string {
	if p.Risk != nil && p.Risk.Grade != "" {
		return p.Risk.Grade
	}
	return p.RiskGrade
}

// say prints what became of a proposal: its state and grade, what it still lacks to be approved, and where a person approves.
func (p serverProposal) say(out io.Writer, what string) {
	line := fmt.Sprintf("%s: proposal %s is %s", what, p.ID, strings.ReplaceAll(p.State, "_", " "))
	if p.Already {
		line = fmt.Sprintf("%s: already proposed: %s is %s", what, p.ID, strings.ReplaceAll(p.State, "_", " "))
	}
	if g := p.grade(); g != "" {
		line += ", risk grade " + g
	}
	fmt.Fprintln(out, line)
	if n := p.needs(); n != nil {
		for _, m := range n.Missing {
			fmt.Fprintln(out, "  still needed: "+m.Message)
		}
	}
	if p.State == "in_review" || p.State == "approved" {
		fmt.Fprintf(out, "  nothing is stored yet: the proposal is approved (POST /v1/proposals/%s:approve) and merged (POST /v1/proposals/%s:merge) by the people the grade asks for\n", p.ID, p.ID)
	}
}

// serverClient opens the client of the server the command names.
func serverClient(w wiring, f serverFlags) (*cli.Client, error) {
	s, err := cli.Resolve(f.endpoint, f.token, f.config, w.env)
	if err != nil {
		return nil, err
	}
	return cli.NewClient(s, w.client), nil
}

// notFound tells an answer of a server that the document is not there.
func notFound(err error) bool {
	var pe *cli.ProblemError
	return errors.As(err, &pe) && pe.Status == 404
}

// importOverServer sends the source and the mapping of an import as one proposal: both documents are in it, so the merge checks them together.
func importOverServer(f importFlags, out io.Writer, w wiring) error {
	_, _, docs, err := readImportFiles(f, w)
	if err != nil {
		return err
	}
	c, err := serverClient(w, f.server)
	if err != nil {
		return err
	}
	ctx := context.Background()
	var changes []map[string]any
	var said []string
	for _, d := range docs {
		ch := map[string]any{"kind": d.kind, "name": d.id, "schema_version": ingest.ItemSchemaVersion, "body": json.RawMessage(d.body)}
		word := "added"
		have, err := c.Get(ctx, "/v1/"+d.kind+"-definitions/"+d.id, nil)
		switch {
		case err == nil:
			var it struct {
				ItemID      string `json:"item_id"`
				ContentHash string `json:"content_hash"`
			}
			if err := json.Unmarshal(have.Data, &it); err != nil {
				return kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
			}
			hash, err := definitions.RevisionHash(d.kind, ingest.ItemSchemaVersion, d.body)
			if err != nil {
				return err
			}
			if hash == it.ContentHash {
				said = append(said, d.kind+" "+d.id+" unchanged")
				continue
			}
			ch["item_id"], word = it.ItemID, "changed"
		case !notFound(err):
			return err
		}
		changes = append(changes, ch)
		said = append(said, d.kind+" "+d.id+" "+word)
	}
	if len(changes) == 0 {
		fmt.Fprintf(out, "nothing changed: the server already holds %s as they are\n", strings.Join(docIDs(docs), " and "))
		return nil
	}
	p, err := proposeOverServer(ctx, c, "ingest import", f.message, definitions.OriginImport, changes)
	if err != nil {
		return err
	}
	p.say(out, strings.Join(said, ", "))
	return nil
}

// proposeOverServer opens a branch with the changes and puts its proposal in review; a step that fails closes the proposal, so that nothing is left open.
func proposeOverServer(ctx context.Context, c *cli.Client, command, message string, origin definitions.Origin, changes []map[string]any) (serverProposal, error) {
	title := strings.TrimSpace(message)
	if title == "" {
		title = "praxium " + command
	}
	if len(title) > definitions.DefaultMaxNameLen {
		title = title[:definitions.DefaultMaxNameLen]
	}
	opened, err := c.Change(ctx, "/v1/branches", map[string]any{"name": "cli/" + strings.ReplaceAll(command, " ", "-"), "title": title, "summary": message, "origin": string(origin)})
	if err != nil {
		return serverProposal{}, err
	}
	var o struct {
		Branch struct {
			ID      string `json:"branch_id"`
			Version int64  `json:"version"`
		} `json:"branch"`
		Proposal struct {
			ID string `json:"proposal_id"`
		} `json:"proposal"`
	}
	if err := json.Unmarshal(opened.Data, &o); err != nil || o.Proposal.ID == "" {
		return serverProposal{}, kernel.Errorf(kernel.CodeInternal, "the answer of the server is not what this program reads")
	}
	fail := func(err error) (serverProposal, error) {
		_, _ = c.Change(ctx, "/v1/proposals/"+o.Proposal.ID+":close", map[string]any{"close_reason": string(definitions.CloseAbandoned)})
		return serverProposal{}, kernel.Wrap(kernel.CodeOf(err), err, "nothing was stored; the proposal "+o.Proposal.ID+" is closed")
	}
	if _, err := c.Change(ctx, "/v1/branches/"+o.Branch.ID+"/items:batch", map[string]any{"expect_version": o.Branch.Version, "changes": changes}); err != nil {
		return fail(err)
	}
	reviewed, err := c.Change(ctx, "/v1/proposals/"+o.Proposal.ID+":request-review", struct{}{})
	if err != nil {
		return fail(err)
	}
	p := serverProposal{ID: o.Proposal.ID}
	if err := json.Unmarshal(reviewed.Data, &p); err != nil {
		return serverProposal{}, kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
	}
	if p.ID == "" {
		p.ID = o.Proposal.ID
	}
	p, err = withStops(ctx, c, p)
	if err != nil {
		return fail(err)
	}
	if failed := p.failedChecks(); len(failed) > 0 {
		// a change whose check fails cannot be merged by anyone: it is said at once, with the code of each failure, and the proposal is closed so that nothing is left open
		return fail(kernel.Errorf(kernel.CodeInvalidValue, "the check of the change failed (%s)", strings.Join(failed, "; ")))
	}
	return p, nil
}

// withStops reads the proposal the review answered and gives it what stops its merge. The answer of the request for review does not carry that; the proposal read again does
// (blockers and conflicts). It is the proposal the review answered: when the server had this very change open already, that is the one that was open, not the one this call made.
func withStops(ctx context.Context, c *cli.Client, p serverProposal) (serverProposal, error) {
	seen, err := c.Get(ctx, "/v1/proposals/"+p.ID, nil)
	if err != nil {
		return p, err
	}
	var stops serverProposal
	if err := json.Unmarshal(seen.Data, &stops); err != nil {
		return p, kernel.Wrap(kernel.CodeInternal, err, "the answer of the server is not what this program reads")
	}
	p.Blockers, p.Conflicts = stops.Blockers, stops.Conflicts
	return p, nil
}
