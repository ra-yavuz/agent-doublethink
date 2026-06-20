#!/usr/bin/env bash
# Run any command inside the claude-doublethink dev container.
# This repo is mounted at /work; the sibling doublethink checkout is mounted at
# /doublethink, which is exactly where go.work's `use ../doublethink` resolves to
# (the parent of /work is /). Go build/module caches live in named volumes.
#
#   .claude-dev/run.sh go build ./...
#   .claude-dev/run.sh go test ./...
#   .claude-dev/run.sh bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DOUBLETHINK_ROOT="$(cd "$REPO_ROOT/../doublethink" && pwd)"
IMAGE="claude-doublethink-dev"

if ! docker image inspect "$IMAGE" >/dev/null 2>&1; then
  docker build -t "$IMAGE" "$REPO_ROOT/.claude-dev"
fi

docker run --rm -i \
  -v "$REPO_ROOT:/work" \
  -v "$DOUBLETHINK_ROOT:/doublethink:ro" \
  -v claude-doublethink-go-build:/root/.cache/go-build \
  -v claude-doublethink-go-mod:/go/pkg/mod \
  -w /work \
  -e CI=1 \
  "$IMAGE" "$@"
