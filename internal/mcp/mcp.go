// Package mcp is a minimal Model Context Protocol server over stdio (JSON-RPC 2.0),
// implemented with the standard library only so the shipped binary has no MCP-SDK
// dependency. It exposes the coordination tools (peer_join, peer_post, peer_inbox,
// peer_state) that two agents use to keep each other aligned over a doublethink
// channel.
//
// The protocol surface implemented is the subset every MCP host (Claude Code,
// Codex, Gemini) drives: initialize, tools/list, tools/call, plus ping. Anything
// else returns a JSON-RPC "method not found" rather than failing the connection.
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
)

// protocolVersion is the MCP revision this server advertises.
const protocolVersion = "2024-11-05"

// Handler implements the tool behaviours. The server is transport; the handler is
// behaviour, kept separate so it can be tested without stdio.
type Handler interface {
	// Join sets up or joins the coordination channel; returns a human-readable
	// result line for the agent.
	Join(ctx context.Context, args JoinArgs) (string, error)
	// Post sends a structured beat to the partner.
	Post(ctx context.Context, kind, body string) (string, error)
	// Inbox returns the folded partner digest and advances the read cursor.
	Inbox(ctx context.Context) (string, error)
	// State returns the folded partner digest without advancing the cursor.
	State(ctx context.Context) (string, error)
}

// JoinArgs are the inputs to peer_join. Either supply Join (a copy-paste join
// string from peer_invite / `claude-doublethink invite`, which carries
// server+channel+secret) OR Channel+Secret explicitly. Join takes precedence.
type JoinArgs struct {
	Join     string `json:"join"`
	Server   string `json:"server"`
	Channel  string `json:"channel"`
	Secret   string `json:"secret"`
	TTLSec   int64  `json:"ttl_sec"`
	AdminKey string `json:"admin_key"`
}

// Server runs the JSON-RPC loop over a reader/writer pair.
type Server struct {
	h   Handler
	in  *bufio.Reader
	out io.Writer
	mu  sync.Mutex // serializes writes
}

// NewServer wires a handler to stdio-like streams.
func NewServer(h Handler, in io.Reader, out io.Writer) *Server {
	return &Server{h: h, in: bufio.NewReader(in), out: out}
}

// rpcRequest / rpcResponse are JSON-RPC 2.0 framing. id is json.RawMessage so a
// null/absent id (notification) is distinguishable and echoed verbatim.
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads newline-delimited JSON-RPC messages until EOF. MCP stdio framing is
// one JSON object per line.
func (s *Server) Serve(ctx context.Context) error {
	for {
		line, err := s.in.ReadBytes('\n')
		if len(line) > 0 {
			s.handleLine(ctx, line)
		}
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
	}
}

func (s *Server) handleLine(ctx context.Context, line []byte) {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		// Cannot parse: nothing to reply to (no id), drop per JSON-RPC.
		return
	}
	// Notifications (no id) get no response.
	isNotification := len(req.ID) == 0

	result, rerr := s.dispatch(ctx, req)
	if isNotification {
		return
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Result = result
	}
	s.write(resp)
}

func (s *Server) write(resp rpcResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	b = append(b, '\n')
	_, _ = s.out.Write(b)
}

func (s *Server) dispatch(ctx context.Context, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return s.onInitialize(), nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return s.onToolsList(), nil
	case "tools/call":
		return s.onToolsCall(ctx, req.Params)
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
}

func (s *Server) onInitialize() any {
	return map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities": map[string]any{
			"tools": map[string]any{},
		},
		"serverInfo": map[string]any{
			"name":    "claude-doublethink",
			"version": Version,
		},
		"instructions": serverInstructions,
	}
}

// Version is set at build time via -ldflags; defaults to "dev".
var Version = "dev"

const serverInstructions = `Coordinate with a partner agent over an end-to-end-encrypted doublethink channel.
On session start, call peer_join once, then post one 'plan' beat describing your slice and plan.
Post a 'decision', 'blocker', 'question', or 'divergence-flag' only when that event actually happens (not on a timer).
Check peer_inbox at the start of each task to see what your partner changed; judge for yourself whether their decisions diverge from the shared plan, and post a 'divergence-flag' if so. The channel transports the flag; the judgement is yours.`
