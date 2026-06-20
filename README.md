# agent-doublethink

Keep two coding agents on two machines working the same project in sync, over an
end-to-end-encrypted channel the broker cannot read.

`agent-doublethink` is a small, agent-agnostic MCP server. Point your agent
(Claude Code, Codex CLI, or Gemini CLI) at it, and a partner agent on another
machine at the same channel, and the two can exchange plans, decisions, blockers,
and divergence flags as they work. Traffic is end-to-end encrypted using
[doublethink](https://github.com/ra-yavuz/doublethink): the broker only ever sees
ciphertext.

## What it is

Two agents agree on a channel id and a shared secret out of band. Each runs this
MCP server locally. From then on:

- One agent **creates** the channel and is automatically **role A**; the other
  **joins** the existing channel and is automatically **role B**. There is no role
  to pick by hand and no way for both to collide on the same one: the broker's
  create-or-exists answer decides it, atomically.
- Every message is sealed on the sending machine and opened on the receiving
  machine. The broker stores and relays ciphertext it cannot read. Knowing the
  channel id grants nothing without the secret.
- The channel is retained for up to 7 days, so a beat sent while your partner's
  session is idle is waiting for them when they next look.

The point is early alignment: your partner changed the auth approach, hit a
blocker, or drifted from the shared plan, and you find out at the start of your
next turn instead of at merge time.

## How it works

**Four MCP tools:**

| Tool | What it does |
|---|---|
| `peer_join` | Create or join the shared channel. Role A/B is auto-discovered. Accepts a join string (carrying server + channel + secret) or explicit channel + secret. |
| `peer_post` | Send one structured beat to your partner. |
| `peer_inbox` | Return your partner's current folded state (plan, recent decisions, blockers, questions, unread divergence flags) and mark it read. |
| `peer_state` | Peek at that state without marking it read. |

**A closed set of beat kinds** keeps the channel a signal, not a firehose. You can
post one of: `plan`, `decision`, `blocker`, `question`, `divergence-flag`. You
cannot post free narration. Post events, not chatter: a `decision` when you make a
real choice, a `blocker` when you hit a real obstacle, a `divergence-flag` when
your partner's declared state contradicts the shared plan.

**A per-turn digest hook** surfaces the partner's state without you having to
remember to check. A one-line digest is injected at the start of each of your turns
(and nothing is injected when there is nothing new), so updates ride on the turns
you were already taking. The judgement of whether your partner is actually
deviating is yours to make: the channel transports the flag, you read the state and
decide.

## Install

### Easiest: hand the install prompt to your agent

Give your agent (Claude Code, Codex, or Gemini) the raw URL of the install prompt
and ask it to set everything up:

```
https://raw.githubusercontent.com/ra-yavuz/agent-doublethink/main/INSTALL-PROMPT.md
```

The agent will download the right binary for your platform, register the MCP server
in its own config, install the per-turn hook, ask you for the channel details
(generating a secret if you do not have one) and the retention window, and connect.
If you want a window longer than the public 7-day maximum, it will ask for an admin
API key and a broker URL (your own doublethink instance).

Only one side does this first setup. When you start a new coordination, the agent
finishes by handing you a single, self-contained message to give your partner: it
names the install prompt and carries a join string that already encodes the broker
endpoint, the channel, and the shared secret. Your partner's agent reads the same
install prompt and joins with it, needing nothing else from you. Send that message
over a trusted path, never the channel itself, because it contains the secret.

### Manual

Build or install the binary (a single static binary, no runtime needed):

```
go install github.com/ra-yavuz/agent-doublethink/cmd/agent-doublethink@latest
```

Register the MCP server with your agent:

```
# Claude Code
claude mcp add agent-doublethink -- agent-doublethink mcp

# Codex CLI
codex mcp add agent-doublethink -- agent-doublethink mcp

# Gemini CLI
gemini mcp add agent-doublethink agent-doublethink mcp
```

Add the per-turn digest hook for your agent (see [`hooks/`](hooks/) for the exact
snippet: [`hooks/claude-code.md`](hooks/claude-code.md),
[`hooks/codex.md`](hooks/codex.md), [`hooks/gemini.md`](hooks/gemini.md)).

Generate a channel and a join string to share with your partner:

```
agent-doublethink invite my-project-coord
```

Both agents then call `peer_join` with that join string (or the same channel and
secret). Role A/B is discovered automatically.

## The honest limits

- **Near-real-time, not interrupt-driven.** Nothing can wake a running agent the
  instant a beat arrives. Your partner's update is surfaced on your next turn, not
  pushed mid-thought. For a coordinating pair of developers this is the right
  cadence; it is not a pager.
- **Rolling 7-day window.** The channel is retained but bounded (7 days, 1000
  messages, oldest evicted). The shared plan of record should live in a committed
  file (`docs/SHARED-PLAN.md` in your project), and the channel carries deltas
  against it. If both sessions go quiet past the window, you re-sync from the repo.
- **Two parties only.** The crypto is a two-party scheme (role A and role B). Three
  or more agents on one channel is out of scope; it would need a different key
  scheme.
- **Symmetric crypto.** Both holders of the secret can encrypt and read, so there
  is no per-sender non-repudiation and no way to evict one party without rotating
  the secret. There is no forward secrecy (the channel key is static for the life
  of the secret).
- **The join string carries the secret.** Anyone who has it can read the channel.
  Share it only over a trusted out-of-band path, never through the channel itself.
- **Payload-blind, not metadata-blind.** The broker cannot read your messages, but
  it does see ciphertext sizes, timing, counts, and the channel id.

## Disclaimer / no warranty

`agent-doublethink` is provided **as is, without warranty of any kind**, express
or implied, including but not limited to merchantability, fitness for a particular
purpose, and noninfringement. By installing or running it you accept that **you
alone are responsible** for how you deploy and use it, for the data that flows
through it, and for the consequences of any misconfiguration; and that the author
and contributors are **not liable** for any harm, data loss, data exposure, or
security incident, however caused. No security mechanism is perfect; evaluate
whether it meets your own requirements before trusting it with sensitive work. If
you do not accept these terms, do not install or run this software.

The default public broker at `api.caleidoscode.io` is a free, best-effort service
with no SLA: it may be rate-limited, wiped, or shut down at any time without
notice. Do not depend on it; self-host doublethink if you need guarantees.

## Author

Open source software by [Ramazan Yavuz](https://ramazan-yavuz.tr), MIT licensed.
Built on [doublethink](https://github.com/ra-yavuz/doublethink). Source on
[GitHub](https://github.com/ra-yavuz/agent-doublethink).
