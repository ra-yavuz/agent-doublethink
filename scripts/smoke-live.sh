#!/usr/bin/env bash
# End-to-end smoke test against a live doublethink broker.
# Builds the binary, generates a join string, then drives the MCP server for two
# separate "machines" (separate store dirs => A creates, B joins) to prove a beat
# posted by A is folded into B's inbox, end-to-end over the live broker.
#
# Usage: scripts/smoke-live.sh [server-url]
set -euo pipefail

SERVER="${1:-https://api.caleidoscode.io}"
BIN="/tmp/cdt-smoke"
A_DIR="$(mktemp -d)"
B_DIR="$(mktemp -d)"
trap 'rm -rf "$A_DIR" "$B_DIR" "$BIN"' EXIT

echo "== build =="
go build -o "$BIN" ./cmd/claude-doublethink

echo "== invite =="
CH="smoke-$(head -c4 /dev/urandom | od -An -tx1 | tr -d ' \n')"
JOIN="$("$BIN" invite "$CH" --server "$SERVER" | grep -o 'cdt1:[A-Za-z0-9_-]*')"
echo "channel=$CH"
[ -n "$JOIN" ] || { echo "FAIL: no join string produced"; exit 1; }

# A drives MCP: initialize, peer_join (creates => role A), post plan + decision.
echo "== A: join + post via MCP =="
A_OUT="$(printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize"}' \
  "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"peer_join\",\"arguments\":{\"join\":\"$JOIN\"}}}" \
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_post","arguments":{"kind":"plan","body":"smoke: build the thing"}}}' \
  '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"peer_post","arguments":{"kind":"decision","body":"smoke: auth=ed25519"}}}' \
  | CLAUDE_DOUBLETHINK_DIR="$A_DIR" "$BIN" mcp)"
echo "$A_OUT" | grep -q '"role A"\|role A\|created the channel' || { echo "$A_OUT"; echo "FAIL: A did not create as role A"; exit 1; }
echo "PASS: A created the channel (role A)"

sleep 1

# B drives MCP: initialize, peer_join (exists => role B), inbox.
echo "== B: join + inbox via MCP =="
B_OUT="$(printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize"}' \
  "{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"tools/call\",\"params\":{\"name\":\"peer_join\",\"arguments\":{\"join\":\"$JOIN\"}}}" \
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_inbox","arguments":{}}}' \
  | CLAUDE_DOUBLETHINK_DIR="$B_DIR" "$BIN" mcp)"
echo "$B_OUT" | grep -q 'role B\|joined as role B' || { echo "$B_OUT"; echo "FAIL: B did not join as role B"; exit 1; }
echo "PASS: B joined the channel (role B, auto-discovered)"

echo "$B_OUT" | grep -q "build the thing" || { echo "$B_OUT"; echo "FAIL: B did not receive A's plan"; exit 1; }
echo "$B_OUT" | grep -q "auth=ed25519" || { echo "$B_OUT"; echo "FAIL: B did not receive A's decision"; exit 1; }
echo "PASS: B's inbox folded A's plan + decision (E2E over the live broker)"
echo "ALL SMOKE CHECKS PASSED"
