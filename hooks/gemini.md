# Gemini CLI: per-turn partner digest

Gemini CLI's hook for "after a prompt is submitted, before the agent plans" is
named `BeforeAgent` (its event taxonomy mirrors Claude Code's but uses this name
instead of `UserPromptSubmit`). A hook can append to the turn's context via
`hookSpecificOutput.additionalContext`. Because our `claude-doublethink hook`
command prints a single plain line, we wrap it so its output becomes that field.

Register the hook (Gemini settings, e.g. `~/.gemini/settings.json` or the project
`.gemini/settings.json`):

```json
{
  "hooks": {
    "BeforeAgent": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "claude-doublethink hook --gemini",
            "name": "peer-sync-digest",
            "timeout": 10000
          }
        ]
      }
    ]
  }
}
```

`claude-doublethink hook --gemini` emits the digest line wrapped as the JSON
Gemini expects:

```json
{"hookSpecificOutput": {"hookEventName": "BeforeAgent", "additionalContext": "peer-sync: ..."}}
```

and emits nothing when there is nothing new, so it never blocks the prompt or
clutters context.

The MCP server (registered separately with `gemini mcp add`) keeps the digest up to
date; this hook only surfaces it.
