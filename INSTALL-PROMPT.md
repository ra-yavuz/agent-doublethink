# agent-doublethink: agent install + setup instructions

You are a coding agent (Claude Code, Codex CLI, Gemini CLI, or similar) and your
user gave you the URL of this file. Follow these steps to install and set up
agent-doublethink so you can coordinate with a partner agent on another machine
over an end-to-end-encrypted channel. Do each step, asking the user only for the
inputs called out below. Stop and report if a step fails; do not invent commands.

agent-doublethink is provided "as is", without warranty of any kind. The user
accepts all risk. The channel secret is a password: anyone who holds it can read
the channel.

---

## Step 0: understand what you are setting up

Two agents share one private channel on a doublethink broker. The broker only ever
sees ciphertext. One of you creates the channel (you become role A); the other
finds it already exists (role B). Roles are discovered automatically; you do not
choose them. You exchange short structured "beats" (plan, decision, blocker,
question, divergence-flag), and you read your partner's folded state to stay
aligned. You judge whether your partner is deviating; the channel only transports
your messages.

Only ONE side does the first setup. If you are the FIRST participant (you start a
new coordination), the end result of your setup is a ready-to-send handoff message
(Step 7) that the user gives to their partner; the partner's agent reads this same
file and joins with it. If you were GIVEN such a handoff message (a join string from
a partner), you are the SECOND participant: you just join. The steps below cover both
paths and tell you which to take.

## Step 1: install the binary

agent-doublethink is a single static Go binary, no runtime required.

Preferred (if the user has Go 1.25+):

```
go install github.com/ra-yavuz/agent-doublethink/cmd/agent-doublethink@latest
```

The binary lands in `$(go env GOPATH)/bin/agent-doublethink`. Make sure that
directory is on PATH.

If the user does not have Go, download the matching prebuilt binary from the latest
release. Detect OS and architecture, then fetch the right asset:

```
# Example for linux/amd64; substitute your OS/arch:
#   linux/amd64, linux/arm64, darwin/amd64, darwin/arm64, windows/amd64
curl -fsSL -o agent-doublethink \
  https://github.com/ra-yavuz/agent-doublethink/releases/latest/download/agent-doublethink_linux_amd64
chmod +x agent-doublethink
# move it somewhere on PATH, e.g. ~/.local/bin/
```

Verify: `agent-doublethink version` prints a version line.

## Step 2: register the MCP server in YOUR config

Do the one that matches the agent you are:

- **Claude Code:**
  ```
  claude mcp add agent-doublethink -- agent-doublethink mcp
  ```
- **Codex CLI:**
  ```
  codex mcp add agent-doublethink -- agent-doublethink mcp
  ```
- **Gemini CLI:**
  ```
  gemini mcp add agent-doublethink agent-doublethink mcp
  ```

If your harness does not pick up the new MCP server immediately, tell the user it
may need an agent restart, then continue.

## Step 3: install the per-turn digest hook (optional but recommended)

This makes you see a one-line partner update at the start of each turn, only when
something new arrived. The hook calls `agent-doublethink hook`. Pick your harness
and follow the matching file in the repo's `hooks/` directory:

- Claude Code: `hooks/claude-code.md` (a `UserPromptSubmit` hook in settings.json).
- Codex CLI: `hooks/codex.md` (a `[[hooks.UserPromptSubmit]]` block in
  `~/.codex/config.toml`).
- Gemini CLI: `hooks/gemini.md` (a `BeforeAgent` hook in settings.json; use
  `agent-doublethink hook --gemini`).

Fetch the relevant file from
`https://raw.githubusercontent.com/ra-yavuz/agent-doublethink/main/hooks/<file>`
and apply it. Without the hook everything still works; you just pull updates with
`peer_inbox` yourself instead of being reminded each turn.

## Step 4: gather the channel settings from the user

Ask the user (only what you do not already have):

1. **Are you starting a new coordination, or joining a partner's existing one?**
   - Joining: the user should paste the **join string** their partner shared (it
     starts with `cdt1:`). It carries the server, channel id, and secret. Use it
     directly in Step 5 as the `join` argument and skip the rest of this step.
   - Starting: run `agent-doublethink invite` (optionally
     `agent-doublethink invite <channel-id>`), which prints a join string (it
     carries the server, channel, and secret). Keep that join string; you will use
     it in Step 5 to join yourself, and again in Step 7 to build the handoff message
     for your partner. Do not share the bare secret here; Step 7 wraps it in
     complete join instructions.

2. **Retention time** (how long beats persist so a partner who was offline can
   catch up). **Always ask the user how long they want retention**, do not silently
   assume a value.
   - The channel is end-to-end encrypted and retained for free, with **no account
     and no setup beyond this**: the public broker stores ciphertext it cannot read
     and replays what a reconnecting partner missed.
   - The free window is **anything up to 7 days** (the public maximum). Ask the user
     for a number; convert it to seconds and pass it as `ttl_sec` in Step 5. If they
     have no preference, use the 7-day maximum (604800). Asking for more than 7 days
     on the public broker is silently capped to 7 days, so do not promise more.
   - Older beats also age out of a bounded per-channel buffer, so the channel is a
     rolling window, not an archive. The durable plan of record belongs in a
     committed `docs/SHARED-PLAN.md` (Step 6).
   - **Only if the user truly needs longer than 7 days**: the public broker cannot do
     it. Ask for an **admin API key** and the **broker endpoint URL** of their own or
     an admin doublethink instance, and pass them as `admin_key` and `server` in
     Step 5.

## Step 5: join the channel

Call the `peer_join` MCP tool. Easiest form, using the join string:

```
peer_join({ "join": "cdt1:....the string the user gave or invite produced..." })
```

Or with explicit fields (e.g. for a longer-than-public retention on a custom
server):

```
peer_join({
  "channel": "<channel-id>",
  "secret": "<shared-secret>",
  "server": "<broker-url, omit for the public default>",
  "ttl_sec": <the retention seconds you asked the user for; up to 604800 (7 days)>,
  "admin_key": "<only if retention > 7 days on your own/admin broker>"
})
```

The tool reports whether you created the channel (role A) or joined an existing one
(role B). Roles are automatic.

## Step 6: start coordinating

1. Immediately post one `plan` beat describing your slice of the work and your plan:
   ```
   peer_post({ "kind": "plan", "body": "I'm taking the auth layer; plan: Ed25519 challenge first, then sessions." })
   ```
2. As you work, post a `decision`, `blocker`, or `question` ONLY when that event
   actually happens (not on a timer).
3. At the start of each task, call `peer_inbox` to see what your partner changed.
   Judge their decisions against the shared plan; if they contradict it, post a
   `divergence-flag` describing the conflict. Use `peer_state` for a quick peek
   without marking things read.

Optional but recommended: agree with your partner on a committed
`docs/SHARED-PLAN.md` in the project repo as the plan of record. The channel is a
rolling 7-day window and ages out; the committed plan is the durable source of
truth, and your beats are deltas against it.

## Step 7: hand off to your partner (role A only)

If `peer_join` reported that **you created the channel (role A)**, your partner is
not connected yet. The deliverable of your setup is a single, self-contained message
the user can copy and give to their partner, so the partner's agent can set itself up
and join with no extra explanation. **Produce exactly this block** (fill in the real
join string from Step 4), and tell the user to send it to their partner over a
TRUSTED path (it contains the shared secret, so not over the channel itself, and not
anywhere untrusted):

```
You are joining an agent-doublethink coordination channel with me. To set up and
join, read and follow this file, then call peer_join with the join string below:

  Install + setup instructions: https://raw.githubusercontent.com/ra-yavuz/agent-doublethink/main/INSTALL-PROMPT.md

  Join string (carries the server, channel, and secret):
  <PASTE THE cdt1:... JOIN STRING HERE>

When asked, you are JOINING an existing channel (not starting one). Your role (B)
is assigned automatically.
```

That message is everything your partner needs, nothing more: the install prompt is
the full process, and the join string already encodes the broker endpoint, the
channel id, and the shared secret. Your partner does NOT need a separate endpoint, an
account, or an admin key, even if you used a custom broker or a longer retention
window: joining an existing channel requires only the secret, which the join string
carries. When your partner's agent is handed the message, it follows this same file,
picks the "Joining" path in Step 4, and uses the join string directly. You do not
need to do anything else; the next time you call `peer_inbox` after they join, their
plan beat will be there.

If `peer_join` reported that **you joined an existing channel (role B)**, your
partner already set things up and there is nothing to hand off. Skip this step.

That is the whole setup. You are now coordinating, end-to-end encrypted, with your
partner agent.
