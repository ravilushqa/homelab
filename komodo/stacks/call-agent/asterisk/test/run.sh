#!/bin/sh
# Integration test: registration over TLS, a call, SRTP audio both ways, DTMF.
set -eu
cd "$(dirname "$0")"
trap 'docker compose down >/dev/null 2>&1' EXIT
log=$(mktemp)
docker compose ${COMPOSE_OVERRIDE:+-f compose.yaml -f "$COMPOSE_OVERRIDE"} up --build --abort-on-container-exit --exit-code-from test >"$log" 2>&1 || { grep 'test-1' "$log"; exit 1; }
grep 'test-1' "$log"
grep -q "DTMF end accepted with begin '1'" "$log" || { echo "FAIL: the callee got no DTMF"; exit 1; }
echo "OK: DTMF reached the callee"
