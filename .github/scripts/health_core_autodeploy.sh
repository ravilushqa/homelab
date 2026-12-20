#!/usr/bin/env bash
# Called by .github/workflows/health-core-autodeploy.yaml: pull health-core's image through
# Komodo and redeploy the health-core service when the pulled image is not the running one.
# Needs KOMODO_URL, KOMODO_API_KEY, KOMODO_API_SECRET and access to the host's Docker daemon.
set -euo pipefail

STACK=health-core
SERVICE=health-core
CONTAINER=health-core

komodo() { # komodo <read|execute> <json payload>: prints the response body, fails on non-200
  local raw code
  raw=$(curl -sS --connect-timeout 10 --max-time 30 -w '\n%{http_code}' -X POST "$KOMODO_URL/$1" \
    -H "Content-Type: application/json" \
    -H "X-Api-Key: $KOMODO_API_KEY" \
    -H "X-Api-Secret: $KOMODO_API_SECRET" \
    -d "$2")
  code=$(printf '%s' "$raw" | tail -n1)
  if [ "$code" -ne 200 ]; then
    echo "FAIL: Komodo /$1 answered HTTP $code" >&2
    return 1
  fi
  printf '%s' "$raw" | head -n -1
}

# Run an execute request and wait for its update (see komodo-deploy.yaml for the shapes)
run_and_wait() {
  local what="$1" payload="$2" id body status elapsed=0
  id=$(komodo execute "$payload" | jq -er '._id["$oid"]')
  [[ "$id" =~ ^[0-9a-f]{24}$ ]] || { echo "FAIL: $what: bad update id" >&2; return 1; }
  while [ "$elapsed" -lt 600 ]; do
    body=$(komodo read "{\"type\":\"GetUpdate\",\"params\":{\"id\":\"$id\"}}")
    status=$(printf '%s' "$body" | jq -r '.status')
    case "$status" in
      Complete)
        if [ "$(printf '%s' "$body" | jq -r '.success')" = "true" ]; then
          echo "OK: $what"
          return 0
        fi
        echo "FAIL: $what: Komodo reported success=false" >&2
        return 1
        ;;
      Queued|InProgress) sleep 5; elapsed=$((elapsed + 5)) ;;
      *) echo "FAIL: $what: unexpected status $status" >&2; return 1 ;;
    esac
  done
  echo "FAIL: $what: timed out" >&2
  return 1
}

run_and_wait "pull $STACK" "{\"type\":\"PullStack\",\"params\":{\"stack\":\"$STACK\",\"services\":[\"$SERVICE\"]}}"

# The container's image reference (e.g. ghcr.io/ravilushqa/health-core:main) and image id.
# No running container: deploy, so a stopped service comes back with the current image.
running_id=$(docker inspect --format '{{.Image}}' "$CONTAINER" 2>/dev/null || true)
ref=$(docker inspect --format '{{.Config.Image}}' "$CONTAINER" 2>/dev/null || true)
if [ -n "$ref" ]; then
  pulled_id=$(docker image inspect --format '{{.Id}}' "$ref")
  if [ "$pulled_id" = "$running_id" ]; then
    echo "health-core is up to date ($ref)"
    exit 0
  fi
  echo "New image for $ref: ${running_id:7:12} -> ${pulled_id:7:12}"
else
  echo "No $CONTAINER container: deploying"
fi

# health-core serves public routes from its own Docker labels: same gate as komodo-deploy.yaml
python3 -m venv "$RUNNER_TEMP/gate_venv"
"$RUNNER_TEMP/gate_venv/bin/pip" install --quiet pyyaml
"$RUNNER_TEMP/gate_venv/bin/python" .github/scripts/privacy_gate_check.py \
  --source komodo/stacks/traefik/compose.yaml \
  --live-host local \
  --routers komodo/stacks/health-core/compose.yaml \
|| { echo "ABORT: privacy gate FAILED, not deploying health-core" >&2; exit 1; }

run_and_wait "deploy $STACK" "{\"type\":\"DeployStack\",\"params\":{\"stack\":\"$STACK\",\"services\":[\"$SERVICE\"]}}"
