# Claude Code: per-turn partner digest

Claude Code supports a `UserPromptSubmit` hook whose stdout is added as context to
the turn. We use it to surface a one-line partner digest at the start of each of
your turns, and only when something new has arrived (otherwise it prints nothing
and adds zero context).

Add this to your Claude Code settings (`~/.claude/settings.json`, or the project's
`.claude/settings.json`):

```json
{
  "hooks": {
    "UserPromptSubmit": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "claude-doublethink hook"
          }
        ]
      }
    ]
  }
}
```

`claude-doublethink hook` reads the active channel's folded digest and prints one
line like:

```
peer-sync: 1 divergence-flag(s); partner plan: port the auth layer; 2 decision(s)
```

It exits 0 and prints nothing when there is nothing new since your last turn, so it
never clutters your context. The MCP server (configured separately) is what keeps
the digest up to date; this hook only surfaces it.
