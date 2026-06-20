package mcp

import (
	"context"
	"encoding/json"

	"github.com/ra-yavuz/claude-doublethink/internal/coord"
)

// toolDef is one entry in tools/list.
type toolDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
}

func obj(props map[string]any, required ...string) map[string]any {
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	} else {
		m["required"] = []string{}
	}
	m["additionalProperties"] = false
	return m
}

func str(desc string) map[string]any  { return map[string]any{"type": "string", "description": desc} }
func intp(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

func (s *Server) onToolsList() any {
	kinds := coord.Kinds()
	kindStrs := make([]string, len(kinds))
	for i, k := range kinds {
		kindStrs[i] = string(k)
	}
	tools := []toolDef{
		{
			Name: "peer_join",
			Description: "Join or create the shared end-to-end-encrypted coordination channel with your partner agent. " +
				"Call this once at session start. Role (A/B) is discovered automatically: the side that creates the channel is A, the side that finds it already exists is B. " +
				"If retention exceeds the broker's public maximum (7 days), supply admin_key and a custom server.",
			InputSchema: obj(map[string]any{
				"join":      str("A join string (cdt1:...) from your partner, carrying server+channel+secret. Supply this OR channel+secret. This is the easiest path: paste what your partner shared."),
				"channel":   str("The shared channel id both agents agree on out of band (alternative to join)."),
				"secret":    str("The shared high-entropy secret S (both agents must use the same one; share it out of band, never via the channel). Alternative to join."),
				"server":    str("doublethink broker base URL. Omit to use the public default https://api.caleidoscode.io."),
				"ttl_sec":   intp("Requested retention window in seconds (default 604800 = 7 days, the public maximum). Older beats age out."),
				"admin_key": str("Admin API key, only needed to exceed the public 7-day retention on your own/admin broker."),
			}),
		},
		{
			Name: "peer_post",
			Description: "Send one structured beat to your partner. kind must be one of: " + join(kindStrs, ", ") + ". " +
				"Post events, not narration: a 'decision' when you make a real choice, a 'blocker' when you hit a real obstacle, a 'divergence-flag' when your partner's declared state contradicts the shared plan.",
			InputSchema: obj(map[string]any{
				"kind": map[string]any{"type": "string", "enum": kindStrs, "description": "The beat kind."},
				"body": str("Short text. A headline, not a diff."),
			}, "kind", "body"),
		},
		{
			Name: "peer_inbox",
			Description: "Return your partner's current folded state (plan, recent decisions/blockers/questions, unread divergence-flags) and mark it read, so the per-turn hook stays quiet until something new arrives. Call at the start of each task.",
			InputSchema: obj(map[string]any{}),
		},
		{
			Name:        "peer_state",
			Description: "Peek at your partner's current folded state WITHOUT marking it read. Use for a quick 'where is my partner right now?' check before starting a sub-task.",
			InputSchema: obj(map[string]any{}),
		},
	}
	return map[string]any{"tools": tools}
}

type callParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (s *Server) onToolsCall(ctx context.Context, raw json.RawMessage) (any, *rpcError) {
	var p callParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
	}
	switch p.Name {
	case "peer_join":
		var a JoinArgs
		if err := json.Unmarshal(p.Arguments, &a); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid peer_join args: " + err.Error()}
		}
		out, err := s.h.Join(ctx, a)
		return toolResult(out, err), nil
	case "peer_post":
		var a struct {
			Kind string `json:"kind"`
			Body string `json:"body"`
		}
		if err := json.Unmarshal(p.Arguments, &a); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid peer_post args: " + err.Error()}
		}
		out, err := s.h.Post(ctx, a.Kind, a.Body)
		return toolResult(out, err), nil
	case "peer_inbox":
		out, err := s.h.Inbox(ctx)
		return toolResult(out, err), nil
	case "peer_state":
		out, err := s.h.State(ctx)
		return toolResult(out, err), nil
	default:
		return nil, &rpcError{Code: -32602, Message: "unknown tool: " + p.Name}
	}
}

// toolResult shapes a tool outcome into MCP's content array. Errors are returned as
// content with isError=true (the MCP convention) rather than a transport error, so
// the agent sees the message and can react.
func toolResult(text string, err error) any {
	if err != nil {
		text = "error: " + err.Error()
		return map[string]any{
			"content": []any{map[string]any{"type": "text", "text": text}},
			"isError": true,
		}
	}
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
	}
}

func join(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}
