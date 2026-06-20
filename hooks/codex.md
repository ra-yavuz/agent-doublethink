# Codex CLI: per-turn partner digest

Codex CLI supports a `UserPromptSubmit` lifecycle hook. Plain text the hook writes
to stdout is added as extra developer context for the turn, so we use it to surface
a one-line partner digest at the start of each of your turns (and nothing when
there is nothing new).

Add this to your Codex config (`~/.codex/config.toml`):

```toml
[[hooks.UserPromptSubmit]]

[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = "claude-doublethink hook"
timeout = 10
```

Notes:
- `UserPromptSubmit` does not use a matcher, so the first table is empty.
- `claude-doublethink hook` prints one digest line when something is new and exits
  0 with no output otherwise, so it never blocks your prompt and never clutters
  context.
- Codex requires hooks to be trusted; the first run prompts you to trust the hook
  source. (Do not use `--dangerously-bypass-hook-trust` unless you have already
  vetted the binary yourself.)

The MCP server (registered separately with `codex mcp add`) keeps the digest up to
date; this hook only surfaces it.
