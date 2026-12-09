package mcpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/ysk6506/praxium/backend/internal/access"
	"github.com/ysk6506/praxium/backend/internal/kgread"
)

// logRead writes the read record of a tool call: one line per call (REQ-514, kg-mcp.md 9). It names the token and the
// trace of the call, the KG, the tool, the object types touched, the ids the caller named, how many results and whether
// they were cut, the version that answered, and the client as it called itself (cleaned and cut short). It carries no
// value of a filter and no value of an attribute.
func (h *Handler) logRead(ex *exchange, tool string, res Result, took time.Duration) {
	outcome := "ok"
	if res.Problem != nil {
		outcome = res.Problem.Code
	}
	gen, seq, masked := inspectResult(res.Structured)
	ver := readVersion{generation: gen, changeSeq: seq, masked: masked}
	h.keepRead(ex, tool, res, outcome, took, ver)
	h.cfg.Log.Info("mcp_read",
		slog.Bool("read_record", true),
		slog.String("trace_id", ex.a.trace),
		slog.String("token_id", ex.subject.TokenID),
		slog.String("account", ex.subject.ID),
		slog.String("kg", cleanShort(res.Read.KG)),
		slog.String("tool", tool),
		slog.Any("object_types", cleanList(res.Read.ObjectTypes)),
		slog.Any("object_ids", cleanList(res.Read.ObjectIDs)),
		slog.Int("result_count", res.Read.Count),
		slog.Bool("truncated", res.Read.Truncated),
		slog.String("outcome", outcome),
		slog.String("protocol_version", ex.version),
		slog.String("client_info", clientInfoOf(ex.req)),
		slog.String("traceparent", metaText(ex.req, "traceparent", 55)),
		slog.Int64("duration_ms", took.Milliseconds()),
	)
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, cleanShort(s))
	}
	return out
}

// clientInfoOf is "name/version" of the client as it wrote itself in _meta (2026-07-28 only; the older versions say it
// once at initialize and the server remembers nothing), cleaned and cut short: it is the caller's own text.
func clientInfoOf(req *rpcRequest) string {
	info, ok := objectAt(req.params, "_meta", metaInfoKey)
	if !ok {
		return ""
	}
	name, _ := info["name"].(string)
	ver, _ := info["version"].(string)
	n, _ := kgread.CleanText(name, clientText)
	v, _ := kgread.CleanText(ver, clientText)
	if v == "" {
		return n
	}
	return n + "/" + v
}

// metaText is a string member of params._meta, cleaned and cut to max characters.
func metaText(req *rpcRequest, key string, max int) string {
	meta, ok := objectAt(req.params, "_meta")
	if !ok {
		return ""
	}
	s, _ := meta[key].(string)
	out, _ := kgread.CleanText(s, max)
	return out
}

// readVersion is the version that answered a call and how many attributes the grade masked.
type readVersion struct {
	generation, changeSeq int64
	masked                int
}

// keepRead writes the same record into the audit record (REQ-514, ADR-0194): the fields of the log line, the version that answered (the generation and
// the change number of the KG) and how many attributes were masked by the grade. It holds no value of a filter and no value of an attribute.
func (h *Handler) keepRead(ex *exchange, tool string, res Result, outcome string, took time.Duration, ver readVersion) {
	if h.cfg.Audit == nil {
		return
	}
	result := access.OutcomeOK
	if res.Problem != nil {
		result = access.OutcomeRefused
	}
	e := access.AuditEntry{
		At: h.cfg.Clock.Now(), Actor: ex.subject.ID, ActorKind: string(ex.subject.Kind), Action: access.ActionMCPRead, TargetKind: "tool", TargetID: tool,
		KG: cleanShort(res.Read.KG), Outcome: result, TraceID: ex.a.trace,
		Detail: map[string]any{
			"token_id": ex.subject.TokenID, "object_types": cleanList(res.Read.ObjectTypes), "object_ids": cleanList(res.Read.ObjectIDs),
			"result_count": res.Read.Count, "truncated": res.Read.Truncated, "code": outcome, "protocol_version": ex.version,
			"client_info": clientInfoOf(ex.req), "traceparent": metaText(ex.req, "traceparent", 55), "duration_ms": took.Milliseconds(),
			"generation": ver.generation, "change_seq": ver.changeSeq, "masked_attributes": ver.masked,
		},
	}
	if reads := access.ReadsDetail(res.Read.Reads); reads != nil && res.Problem == nil {
		e.Detail[access.ReadsKey] = reads
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.cfg.Audit.Append(ctx, e); err != nil {
		h.cfg.Log.Error("the read record of a call could not be written to the audit record", "error", err.Error(), "trace_id", ex.a.trace)
	}
}

// inspectResult reads, from what a tool answered, the version of the KG it came from and how many attributes were masked.
func inspectResult(structured any) (generation, changeSeq int64, masked int) {
	if structured == nil {
		return 0, 0, 0
	}
	raw, err := json.Marshal(structured)
	if err != nil {
		return 0, 0, 0
	}
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return 0, 0, 0
	}
	if top, ok := doc.(map[string]any); ok {
		if meta, ok := top["meta"].(map[string]any); ok {
			generation, changeSeq = int64Of(meta["generation"]), int64Of(meta["change_seq"])
		}
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if m, ok := x["masked"].(bool); ok && m {
				masked++
			}
			for _, e := range x {
				walk(e)
			}
		case []any:
			for _, e := range x {
				walk(e)
			}
		}
	}
	walk(doc)
	return generation, changeSeq, masked
}
