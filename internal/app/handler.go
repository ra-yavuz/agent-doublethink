// Package app wires the coordination runtime to the MCP handler interface and
// provides the shared setup (store location, channel state) used by both the MCP
// server and the CLI subcommands.
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ra-yavuz/agent-doublethink/internal/coord"
	"github.com/ra-yavuz/agent-doublethink/internal/mcp"
)

// DefaultStoreDir returns the per-user state directory (~/.agent-doublethink),
// honoring AGENT_DOUBLETHINK_DIR for tests and custom setups.
func DefaultStoreDir() string {
	if d := os.Getenv("AGENT_DOUBLETHINK_DIR"); d != "" {
		return d
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agent-doublethink"
	}
	return filepath.Join(home, ".agent-doublethink")
}

// Handler implements mcp.Handler against a coord runtime. It lazily binds to the
// "active" channel: peer_join establishes it; the other tools operate on it. The
// active channel is remembered in a PER-PROJECT marker file so a fresh MCP process
// (the host may relaunch the server) reattaches to the channel set up earlier, and
// so a channel set up in one project never surfaces while working in another.
type Handler struct {
	store      *coord.Store
	dir        string
	projectKey string

	mu      sync.Mutex
	rt      *coord.Runtime
	channel string
}

// NewHandler builds a handler rooted at the given store dir, scoped to the current
// project (the git root of the working directory, else the working directory).
func NewHandler(dir string) (*Handler, error) {
	store, err := coord.NewStore(dir)
	if err != nil {
		return nil, err
	}
	h := &Handler{store: store, dir: dir, projectKey: ProjectKey()}
	// Reattach to a previously active channel for THIS project, if one was recorded.
	if ch := h.readActive(); ch != "" {
		if err := h.bind(ch); err != nil {
			// A stale/incomplete active marker is not fatal; peer_join can reset it.
			h.channel = ""
		}
	}
	return h, nil
}

func (h *Handler) activePath() string { return ActivePath(h.dir, h.projectKey) }

func (h *Handler) readActive() string {
	b, err := os.ReadFile(h.activePath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (h *Handler) writeActive(channel string) error {
	return os.WriteFile(h.activePath(), []byte(channel+"\n"), 0o600)
}

// bind builds the runtime for an already-joined channel from its persisted state.
func (h *Handler) bind(channel string) error {
	st, err := h.store.Load(channel)
	if err != nil {
		return err
	}
	if st.Secret == "" || st.Role == "" || st.Server == "" {
		return errors.New("channel not fully joined")
	}
	sess, err := coord.SessionFor(st.Secret, st.Role)
	if err != nil {
		return err
	}
	rt, err := coord.NewRuntime(h.store, st, sess)
	if err != nil {
		return err
	}
	h.rt = rt
	h.channel = channel
	return nil
}

func (h *Handler) current() (*coord.Runtime, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rt == nil {
		return nil, errors.New("no active channel: call peer_join first")
	}
	return h.rt, nil
}

// Join implements mcp.Handler. It accepts either a join string (a.Join, which
// carries server+channel+secret) or explicit channel+secret. The join string wins.
func (h *Handler) Join(ctx context.Context, a mcp.JoinArgs) (string, error) {
	server, channel, secret := a.Server, a.Channel, a.Secret
	if a.Join != "" {
		j, err := coord.DecodeJoinString(a.Join)
		if err != nil {
			return "", err
		}
		server, channel, secret = j.Server, j.Channel, j.Secret
	}
	if channel == "" || secret == "" {
		return "", errors.New("peer_join needs either a join string or both channel and secret")
	}
	ttl := a.TTLSec
	if ttl == 0 {
		ttl = 604800 // default to the public 7-day maximum
	}
	res, err := coord.Join(ctx, h.store, server, channel, secret, ttl, a.AdminKey)
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := h.bind(channel); err != nil {
		return "", err
	}
	if err := h.writeActive(channel); err != nil {
		return "", err
	}
	// Start the background subscriber so inbound beats fold immediately.
	if err := h.rt.Start(ctx); err != nil {
		return "", fmt.Errorf("joined but could not attach: %w", err)
	}
	roleWord := "joined as role B (your partner created the channel)"
	if res.Created {
		roleWord = "created the channel as role A (waiting for your partner to join)"
	}
	return fmt.Sprintf("Connected to %q on %s; %s. Now post one 'plan' beat describing your slice and plan.",
		res.Channel, res.Server, roleWord), nil
}

// Post implements mcp.Handler.
func (h *Handler) Post(ctx context.Context, kind, body string) (string, error) {
	rt, err := h.current()
	if err != nil {
		return "", err
	}
	if err := rt.Post(ctx, coord.Kind(kind), body); err != nil {
		return "", err
	}
	return fmt.Sprintf("posted %s beat to your partner", kind), nil
}

// Inbox implements mcp.Handler.
func (h *Handler) Inbox(ctx context.Context) (string, error) {
	rt, err := h.current()
	if err != nil {
		return "", err
	}
	// Make sure we are connected, then fold everything the broker has (catch-up +
	// live) before reading, so the result is deterministic, not racing a goroutine.
	if err := rt.Start(ctx); err != nil {
		return "", err
	}
	rt.Drain(ctx)
	d, err := rt.Inbox()
	if err != nil {
		return "", err
	}
	return renderDigest(d), nil
}

// State implements mcp.Handler.
func (h *Handler) State(ctx context.Context) (string, error) {
	rt, err := h.current()
	if err != nil {
		return "", err
	}
	if err := rt.Start(ctx); err != nil {
		return "", err
	}
	rt.Drain(ctx)
	d, err := rt.State()
	if err != nil {
		return "", err
	}
	return renderDigest(d), nil
}

// renderDigest formats a digest for an agent to read.
func renderDigest(d *coord.Digest) string {
	if d.Empty() {
		return "Your partner has not posted anything yet."
	}
	var b strings.Builder
	if d.Plan != "" {
		b.WriteString("Partner's current plan: " + d.Plan + "\n")
	}
	writeList(&b, "Divergence flags (judge these against your plan)", d.Divergences)
	writeList(&b, "Blockers", d.Blockers)
	writeList(&b, "Decisions", d.Decisions)
	writeList(&b, "Questions", d.Questions)
	return strings.TrimRight(b.String(), "\n")
}

func writeList(b *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	b.WriteString(title + ":\n")
	for _, it := range items {
		b.WriteString("  - " + it + "\n")
	}
}
