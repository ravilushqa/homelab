# Runbook: Hermes privacy bootstrap (Umami exclusions before routing)

Hermes puts credentials and one-use tickets in URLs (`?ticket=`, `?token=`, `?code=&state=`,
`?relay_ticket=`). The global `umami@docker` middleware on `websecure` can expose these query
strings to Umami: the umami-feeder plugin (v1.4.0) builds the tracked URL from `req.URL.String()`
(path + query) and submits it when the response status is trackable. So these paths are excluded
**before** any Hermes route exists. This is a precaution: no leak has been observed, and it is not
established that WebSocket upgrades (hijacked connections) are recorded at all.

## Exclusions (`komodo/stacks/traefik/compose.yaml`)

| Label | Covers | Source (hermes_cli) |
| --- | --- | --- |
| `ignoreURLs[3]` | `/login`, `/auth` and `/auth/**`, `/api/auth` and `/api/auth/**` (OAuth callback, native token/refresh, password login, `ws-ticket`) | `dashboard_auth/routes.py` |
| `ignoreURLs[4]` | Exact static WebSockets: `/api/ws`, `/api/pty`, `/api/console`, `/api/pub`, `/api/events`, `/api/host-terminal`, `/api/display/ws`, `/api/audio/transcribe-stream`, `/api/audio/speak-stream` | `web_routers/*.py` `@router.websocket` |
| `ignoreURLs[5]` | Ticket helpers and redeem paths: `/api/webapp/socket-ticket`, `/api/files/ticket`, `/api/fs/download`, `/api/files/stream`, `/api/files/download` (legacy `?token=`); proxy namespaces `/api/relay/**`, `/api/plugins/**` | `web_server_file_tickets.py` `ROUTES`, `web_server.py`, `webapp_relay_proxy.py`, `web_server_dashboard.py` |

Scope notes:

- **Every hostname.** Umami matches the path only (no host), so a matching path on any site behind
  Traefik is also not tracked. Accepted by Ravil.
- **Shared namespaces.** Relayed sockets (`/api/relay/{connection_id}/{path}`) and plugin sockets
  (`/api/plugins/{name}/{path}`) share their prefix with relayed and plugin REST. Excluding the
  prefix also hides that REST traffic. Plugin socket tickets normally travel in the WebSocket
  subprotocol header, but outside the webapp surface a query `?ticket=` can still reach the plugin gate.
- **Not excluded:** other Hermes pages and APIs (for example `/`, `/chat`, `/api/sessions`, `/api/files/read`).
- Patterns are anchored Go `regexp` (RE2): capturing groups only, no lookaround, and an optional
  `(\?.*)?` query suffix. In the YAML source they are written as `\\?` and `$$`; Compose turns them into `\?` and `$`.
- **Access logs are separate.** `--accesslog.fields.{queryparameters,headers}.defaultmode=drop` keeps
  query strings out of the Traefik access log. It does not affect Umami, and these labels do not affect logs.

Tests: `python3 -m unittest discover -s .github/scripts -p 'test_*.py'`. `test_hermes_privacy.py` checks
the exact label values, matches and lookalikes using synthetic markers, and that `[0..2]` are unchanged. In stage 2 it
also forbids any Hermes Komodo stack or Docker-label route, allows only the reviewed `hermes` file-provider router, and
requires the gate to enforce `[3..5]` while that route exists.

## Rollout (staged; do not reorder)

1. **Stage 1 (this change):** labels only, with no Hermes route. The required gate
   (`privacy_gate_check.py`, used by `komodo-deploy.yaml` and the nightly `privacy-gate.yaml`)
   still checks only the live `ignoreURLs[0..2]`. Requiring `[3..5]` before they are deployed would
   fail the very deploy that ships them.
2. **Verify live** after the traefik deploy (read-only). Run from a local machine shell; it SSHes
   to the Komodo host as `claw` (not root) and only runs `docker inspect` on the `traefik` container:

   ```bash
   ssh claw@192.168.1.166 'for i in 3 4 5; do docker inspect --format \
     "{{index .Config.Labels \"traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[$i]\"}}" traefik; done'
   ```

   Each value must equal the normalized pattern in `test_hermes_privacy.py` `EXPECTED`, ending in a single `$`.
   Then send one request to an excluded path and one to an ordinary path on an existing host, and confirm in Umami
   that only the ordinary one appears. Use a standard browser User-Agent for the ordinary (positive-control)
   request: Umami acceptance was observed to depend on the User-Agent (see result below).

   **Result (done):** the label check passed (all six `ignoreURLs[0..5]` in the running Traefik). The first Umami
   smoke used the custom User-Agent `Hermes-Privacy-Verification/1.0`, and even its ordinary-path control produced
   no event, so it was inconclusive. That was a flaw in the probe, not proof of an Umami outage. The rerun through
   the existing `whoami` ingress sent five requests, all `200`:
   - **Same standard Android browser User-Agent (four requests):** ordinary control → **1** Umami event; auth
     callback → **0**; `/api/ws` → **0**; file-ticket download → **0**. This is a valid positive-control proof that
     the excluded paths are dropped.
   - **Old custom User-Agent (fifth request):** a second ordinary control → **0** events, which shows Umami
     acceptance depends on the User-Agent (which Umami/feeder filter does it is not established).

   Both ordinary controls were independently matched in the access log to `websecure-whoami@docker`. The excluded
   requests are not individually matched there, because their queries are dropped from the access log, so their
   unique markers cannot be correlated.
3. **Stage 2 (PR #957, draft), only after step 2:** the gate requires `[3..5]` exactly (source and live) on top of
   `[0..2]`, and the Hermes route is added. This is implemented on the #957 branch but **not live**. Since the
   stage-1 deploy its source and live halves both pass; never make `[3..5]` optional.
   Details: `docs/runbooks/hermes-mobile-https.md`.

## Open blockers

- Server side is done: stage 1 (PR #958, `252d706`) is CI-deployed, the label check and the Umami smoke in step 2
  passed, and the stage-2 gate passes source and live (all six `ignoreURLs[0..5]`). A real backend chat and
  reconnect run over the LAN (password → cookie → WS ticket → `/api/ws`, `session.create`/`prompt.submit`, then
  `session.resume` on a new ticket) passed; see `docs/runbooks/hermes-mobile-https.md`.
- Native Android LAN **login only** is confirmed (by Ravil). Chat and WebSocket reconnect **in the Android app UI**
  are **not** confirmed, neither on LAN nor through the public route, and cellular is untested. Whether that check
  may be finished after the HTTPS rollout is an operator decision that has not been made.
- Publishing #957 (ready + merge) needs explicit operator approval. `dashboard.public_url` stays unset until then.
