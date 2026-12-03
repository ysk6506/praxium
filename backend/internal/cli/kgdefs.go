package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

// runKGDefinitions handles `praxium kg definitions accept`: it takes a KG back to the definitions the server holds when the server is
// behind them, a program taken back to a release before (ADR-0142 decision 20, ADR-0164). -dry-run says first what the next run leaves
// out of the rows of now.
func runKGDefinitions(ctx context.Context, c *Client, opts options, w io.Writer) error {
	if len(opts.rest) < 3 || opts.rest[2] != "accept" {
		return usageError{msg: "kg definitions needs accept"}
	}
	fs := flag.NewFlagSet("kg definitions accept", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	kg, dryRun := fs.String("kg", "main", ""), fs.Bool("dry-run", false, "")
	positional, err := parseMixed(fs, opts.rest[3:])
	if err != nil {
		return err
	}
	if len(positional) > 0 {
		return usageError{msg: "kg definitions accept takes no word; name the KG with -kg"}
	}
	env, err := c.Change(ctx, kgPath(*kg)+"/definitions:accept", map[string]any{"dry_run": *dryRun})
	if err != nil {
		return err
	}
	if opts.asJSON {
		return printOne(w, env, true)
	}
	var data acceptData
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return transportError{err: err}
	}
	return printAccept(w, data)
}

// acceptData is the data of the answer of an acceptance.
type acceptData struct {
	KG      string       `json:"kg"`
	Outcome string       `json:"outcome"`
	From    acceptSide   `json:"from"`
	To      acceptSide   `json:"to"`
	FromSeq int64        `json:"from_change_seq"`
	Leaving []acceptType `json:"leaving"`
}

type acceptSide struct {
	SetNo    int64   `json:"definition_set_no"`
	Model    string  `json:"model_hash"`
	Standard *string `json:"standard_model_hash"`
}

type acceptType struct {
	TypeNo    int     `json:"type_no"`
	Type      *string `json:"object_type"`
	Attrs     []int   `json:"attribute_nos"`
	Whole     bool    `json:"whole_type"`
	Objects   int64   `json:"objects"`
	Estimated bool    `json:"estimated"`
}

// printAccept says what the acceptance found and did, and what comes next.
func printAccept(w io.Writer, d acceptData) error {
	var b strings.Builder
	switch d.Outcome {
	case "nothing_to_do":
		fmt.Fprintf(&b, "KG %s: nothing to do. The server writes with what the KG writes with, or is ahead of it and moves it by itself.\n", d.KG)
	case "would_accept":
		fmt.Fprintf(&b, "KG %s: the server is behind the definitions the KG writes with; an acceptance takes the KG back to the server's (dry run, nothing written).\n", d.KG)
	default:
		fmt.Fprintf(&b, "KG %s: took back to the definitions of the server from change %d.\n", d.KG, d.FromSeq)
	}
	fmt.Fprintf(&b, "  the KG wrote with   D-%d (model %s%s)\n  the server holds    D-%d (model %s%s)\n", d.From.SetNo, short(d.From.Model),
		standardOf(d.From.Standard), d.To.SetNo, short(d.To.Model), standardOf(d.To.Standard))
	if d.Outcome != "nothing_to_do" {
		b.WriteString(leavingText(d.Leaving))
	}
	switch d.Outcome {
	case "would_accept":
		b.WriteString("Run it again without -dry-run to take the KG back.\n")
	case "accepted":
		b.WriteString("The next run computes the whole KG again (the definitions changed: start it with the safeguard definitions_changed accepted). " +
			"If a mapping uses an attribute the server's model has not, put the definitions back with praxium definitions revert.\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// leavingText lists what the next run leaves out of the rows of now.
func leavingText(types []acceptType) string {
	if len(types) == 0 {
		return "  no value leaves the rows of now.\n"
	}
	var b strings.Builder
	b.WriteString("  the next run leaves these values out of the rows of now (they stay in the history):\n")
	for _, t := range types {
		name := fmt.Sprintf("type %d", t.TypeNo)
		if t.Type != nil {
			name = fmt.Sprintf("%s (type %d)", *t.Type, t.TypeNo)
		}
		what := "attributes " + joinInts(t.Attrs)
		if t.Whole {
			what = "the whole type, which the server's model has not"
		}
		about := ""
		if t.Estimated {
			about = "about "
		}
		fmt.Fprintf(&b, "    %s: %s; %s%d objects have a value now\n", name, what, about, t.Objects)
	}
	return b.String()
}

func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = fmt.Sprint(n)
	}
	return strings.Join(parts, ", ")
}

// short is the first twelve characters of a hash.
func short(hash string) string { return hash[:min(12, len(hash))] }

// standardOf is the standard model of a side, when the record says it.
func standardOf(hash *string) string {
	if hash == nil {
		return ""
	}
	return ", standard model " + short(*hash)
}
