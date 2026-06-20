// Command agent-doublethink is an agent-agnostic MCP server (and a few helper
// subcommands) that lets two coding agents on different machines coordinate over an
// end-to-end-encrypted doublethink channel.
//
// DISCLAIMER: provided "as is", without warranty of any kind. You accept all risk
// from using it. Treat the shared channel secret like a password.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/ra-yavuz/agent-doublethink/internal/app"
	"github.com/ra-yavuz/agent-doublethink/internal/coord"
	"github.com/ra-yavuz/agent-doublethink/internal/mcp"
	cc "github.com/ra-yavuz/doublethink/pkg/clientcrypto"
)

// version is overridden at build time with -ldflags "-X main.version=vX.Y.Z".
var version = "dev"

const disclaimer = `This software is provided "as is", without warranty of any kind, express or
implied. You accept all risk from using it. The shared channel secret is a
password: anyone who holds it can read the channel. Share it only over a trusted
out-of-band path.`

func main() {
	mcp.Version = version
	if len(os.Args) < 2 {
		usage(os.Stderr)
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "mcp":
		err = runMCP(args)
	case "hook":
		err = runHook(args)
	case "invite":
		err = runInvite(args)
	case "join":
		err = runJoin(args)
	case "version", "--version", "-v":
		fmt.Println("agent-doublethink " + version)
	case "help", "--help", "-h":
		usage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage(os.Stderr)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error: "+err.Error())
		os.Exit(1)
	}
}

func usage(w *os.File) {
	fmt.Fprintf(w, `agent-doublethink %s - coordinate two coding agents over an E2E doublethink channel.

Usage:
  agent-doublethink mcp                Run the MCP server over stdio (point your agent's MCP config here).
  agent-doublethink invite [channel]   Generate a fresh channel id + secret and print a join string to share.
  agent-doublethink join <join-string> Join (or create) a channel from a join string, for scripting/testing.
  agent-doublethink hook               Emit the one-line partner digest for a per-turn hook (silent when nothing is new).
  agent-doublethink version            Print the version.

Channels are end-to-end encrypted; the broker only ever sees ciphertext. Role A/B
is discovered automatically (creator = A, joiner = B). Default broker:
https://api.caleidoscode.io. Bring your own with --server on invite/join.

%s
`, version, disclaimer)
}

// runMCP starts the stdio MCP server.
func runMCP(_ []string) error {
	h, err := app.NewHandler(app.DefaultStoreDir())
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv := mcp.NewServer(h, os.Stdin, os.Stdout)
	return srv.Serve(ctx)
}

// runInvite generates a fresh secret (and channel id if not given) and prints a
// join string for the partner.
func runInvite(args []string) error {
	server := coord.DefaultServer
	channel := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--server":
			if i+1 >= len(args) {
				return fmt.Errorf("--server needs a value")
			}
			server = args[i+1]
			i++
		default:
			if strings.HasPrefix(args[i], "-") {
				return fmt.Errorf("unknown flag %q", args[i])
			}
			channel = args[i]
		}
	}
	secret, err := cc.GenerateSecret()
	if err != nil {
		return err
	}
	if channel == "" {
		// A short random channel id derived from a fresh secret's prefix.
		c, err := cc.GenerateSecret()
		if err != nil {
			return err
		}
		channel = "coord-" + strings.ToLower(c[:10])
	}
	js := coord.JoinString{Server: server, Channel: channel, Secret: secret}.Encode()
	fmt.Printf(`Share this join string with your partner over a TRUSTED channel (it contains the secret):

  %s

Both agents call peer_join with channel=%q and the same secret. Role A/B is automatic.
`, js, channel)
	return nil
}

// runJoin joins/creates a channel from a join string (mainly for scripting/tests;
// agents normally call the peer_join MCP tool).
func runJoin(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: agent-doublethink join <join-string> [--admin-key KEY] [--ttl-sec N]")
	}
	j, err := coord.DecodeJoinString(args[0])
	if err != nil {
		return err
	}
	var adminKey string
	var ttl int64 = 604800
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--admin-key":
			if i+1 >= len(args) {
				return fmt.Errorf("--admin-key needs a value")
			}
			adminKey = args[i+1]
			i++
		case "--ttl-sec":
			if i+1 >= len(args) {
				return fmt.Errorf("--ttl-sec needs a value")
			}
			if _, err := fmt.Sscan(args[i+1], &ttl); err != nil {
				return fmt.Errorf("bad --ttl-sec: %w", err)
			}
			i++
		}
	}
	store, err := coord.NewStore(app.DefaultStoreDir())
	if err != nil {
		return err
	}
	res, err := coord.Join(context.Background(), store, j.Server, j.Channel, j.Secret, ttl, adminKey)
	if err != nil {
		return err
	}
	verb := "joined (role B)"
	if res.Created {
		verb = "created (role A)"
	}
	fmt.Printf("%s channel %q on %s\n", verb, res.Channel, res.Server)
	return nil
}

// runHook emits the one-line digest for the active channel (for a per-turn hook).
// It prints nothing and exits 0 when there is nothing new, so hosts can inject the
// stdout verbatim as extra context. With --gemini, the line is wrapped in the JSON
// shape Gemini CLI expects (hookSpecificOutput.additionalContext); plain stdout is
// what Claude Code and Codex consume.
func runHook(args []string) error {
	gemini := false
	for _, a := range args {
		if a == "--gemini" {
			gemini = true
		}
	}
	store, err := coord.NewStore(app.DefaultStoreDir())
	if err != nil {
		return err
	}
	// Read the active channel for THIS project only, so the per-turn hook never
	// surfaces a channel set up for a different project.
	active, err := os.ReadFile(app.ActivePath(app.DefaultStoreDir(), app.ProjectKey()))
	if err != nil {
		return nil // no active channel for this project; stay silent
	}
	channel := strings.TrimSpace(string(active))
	if channel == "" {
		return nil
	}
	st, err := store.Load(channel)
	if err != nil {
		return nil
	}
	// Only surface what is new since the hook last spoke.
	if st.Digest.HighSeq <= st.LastReadSeq {
		return nil
	}
	line := st.Digest.OneLine()
	if line == "" {
		return nil
	}
	if gemini {
		out := map[string]any{
			"hookSpecificOutput": map[string]any{
				"hookEventName":     "BeforeAgent",
				"additionalContext": line,
			},
		}
		b, _ := json.Marshal(out)
		fmt.Println(string(b))
		return nil
	}
	fmt.Println(line)
	return nil
}
