# Dev container for claude-doublethink. Toolchain lives here, never on the host.
# Go 1.25 matches the go.mod floor (doublethink's x/crypto v0.53+ requires go >= 1.25).
FROM golang:1.25-bookworm

RUN apt-get update \
    && apt-get install -y --no-install-recommends git ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /work

# The repo is bind-mounted from the host (a different uid); mark it safe so
# `go build` VCS stamping does not fail on "dubious ownership".
RUN git config --global --add safe.directory /work \
    && git config --global --add safe.directory /doublethink

CMD ["bash"]
