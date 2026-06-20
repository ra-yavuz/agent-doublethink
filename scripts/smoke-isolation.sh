#!/usr/bin/env bash
# Project-isolation smoke test (run inside the dev container).
# Proves the anti-pollution property: a coordination channel set up while working in
# one project is NOT visible from another project, even with the SAME shared store
# dir and the SAME user. Two "projects" are two separate git work trees; the binary's
# project key is the git root of its cwd, so the active-channel marker differs.
#
# Usage: scripts/smoke-isolation.sh [server-url]
set -euo pipefail

SERVER="${1:-https://api.caleidoscode.io}"
BIN="/tmp/cdt-iso"
STORE="$(mktemp -d)"          # ONE shared store dir for both projects (same user)
PROJ_X="$(mktemp -d)/projectX"
PROJ_Y="$(mktemp -d)/projectY"
trap 'rm -rf "$STORE" "$(dirname "$PROJ_X")" "$(dirname "$PROJ_Y")" "$BIN"' EXIT

echo "== build =="
go build -o "$BIN" ./cmd/agent-doublethink

# Two distinct git repos => two distinct project keys.
for p in "$PROJ_X" "$PROJ_Y"; do
  mkdir -p "$p"
  git -C "$p" init -q
  git -C "$p" config user.email t@t.t; git -C "$p" config user.name t
done

CH="iso-$(head -c4 /dev/urandom | od -An -tx1 | tr -d ' \n')"
JOIN="$("$BIN" invite "$CH" --server "$SERVER" | grep -o 'cdt1:[A-Za-z0-9_-]*')"
[ -n "$JOIN" ] || { echo "FAIL: no join string"; exit 1; }

# In PROJECT X: join the channel and post a plan, all with the shared store.
echo "== project X: join + post (cwd=$PROJ_X) =="
( cd "$PROJ_X" && printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize"}' \
  "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"peer_join\",\"arguments\":{\"join\":\"$JOIN\"}}}" \
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_post","arguments":{"kind":"plan","body":"X-ONLY-PLAN"}}}' \
  | AGENT_DOUBLETHINK_DIR="$STORE" "$BIN" mcp >/dev/null )

# The hook, run from PROJECT X, should surface the channel (active marker exists for X).
echo "== project X: hook should see the channel =="
X_HOOK="$( cd "$PROJ_X" && AGENT_DOUBLETHINK_DIR="$STORE" "$BIN" hook || true )"
echo "X hook: ${X_HOOK:-<empty>}"

# The hook, run from PROJECT Y (same store dir), must see NOTHING: no active marker
# for Y, so no digest leaks across projects.
echo "== project Y: hook must be SILENT (cwd=$PROJ_Y) =="
Y_HOOK="$( cd "$PROJ_Y" && AGENT_DOUBLETHINK_DIR="$STORE" "$BIN" hook || true )"
echo "Y hook: ${Y_HOOK:-<empty>}"

# peer_state from project Y must report no active channel (not X's channel).
echo "== project Y: peer_state must report no active channel =="
Y_STATE="$( cd "$PROJ_Y" && printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize"}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_state","arguments":{}}}' \
  | AGENT_DOUBLETHINK_DIR="$STORE" "$BIN" mcp | tail -1 )"
echo "Y peer_state: $Y_STATE"

# Assertions.
fail=0
if [ -n "$Y_HOOK" ]; then echo "FAIL: project Y hook leaked a digest from project X"; fail=1; fi
if echo "$Y_HOOK" | grep -q "X-ONLY-PLAN"; then echo "FAIL: project Y saw X's plan"; fail=1; fi
if echo "$Y_STATE" | grep -q "X-ONLY-PLAN"; then echo "FAIL: project Y peer_state saw X's plan"; fail=1; fi
if ! echo "$Y_STATE" | grep -qi "no active channel\|call peer_join first"; then
  echo "FAIL: project Y peer_state did not report an absent channel"; fail=1; fi

if [ "$fail" -eq 0 ]; then
  echo "PASS: project Y is isolated from project X (no cross-project pollution)"
  echo "ALL ISOLATION CHECKS PASSED"
else
  exit 1
fi
