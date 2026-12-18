# Runbook: Hermes dashboard over HTTPS (Android Direct)

`hermes.ravil.space` → Komodo Traefik (`websecure`, Cloudflare cert) → Hermes dashboard on `192.168.1.65:9119`.
Route: `hermes` router/service in `komodo/stacks/traefik/dynamic/external.yml`; contract test:
`.github/scripts/test_hermes_route.py`.

Auth is Hermes-native only: the built-in password provider plus the existing token, both kept. There is
deliberately no PocketID/OIDC and no Traefik BasicAuth on this router. That is the approved configuration choice
(keep a single, native auth layer the Android client is known to handle), not a proven limitation of every Android
client; the mobile app version has not been identified. Never put passwords, tokens, token hashes or local credential paths in this repo.

## Status: NOT deployable yet

Merging the route to `main` deploys it (the traefik stack redeploys and the file provider picks the route up), so the
PR stays unmerged, without automerge, until every gate below passes. Merge blockers:

1. **Phone LAN gate** (not done yet): on the phone, on Wi-Fi, against `http://192.168.1.65:9119`, log in with the
   password and hold a chat, including a reconnect (screen off/on, app backgrounded). Only the backend side
   (LAN password login, API 200 vs anonymous 401, WS ticket, authorized WS connect) has been verified.
2. **Umami analytics gate** (unresolved, see below; with fix A, its stage 1 must be merged and verified live first).

## Privacy: Umami may record Hermes URLs (merge blocker)

The `websecure` entrypoint applies `crowdsec@docker,umami@docker` to every router, including file-provider ones, so
the global Umami feeder (`traefik-umami-feeder` v1.4.0, `createNewWebsites=true`) sees every Hermes request URL
(`req.URL.String()`, path + query). This is a risk, not an observed leak. In v1.4.0 (`response_wrapper.go`) the
submission happens on `WriteHeader`/`Write`, filtered by `shouldTrackStatus`, and `Hijack` delegates to the underlying
writer, so a successful WebSocket upgrade is not guaranteed to be recorded; a query-string WS ticket could still be
recorded on other paths (failed/non-upgraded handshakes). Native-auth redirects and any other query-bearing HTTP
request need the same privacy review. The access-log `queryparameters/headers defaultmode=drop` flags only cover the
access log; they guarantee nothing for analytics. The plugin can only filter by `ignoreURLs`, `ignoreUserAgents`,
`ignoreIPs` and `websites`; it has no hostname denylist, and a router cannot opt out of entrypoint middlewares.
`privacy_gate_check.py` only checks the existing health-core exclusions, so it passing says nothing about Hermes.

Pick one minimal fix, get explicit approval, and add a test for it before merging (do not widen global patterns
silently or redesign ingress):

- **A. Scoped `ignoreURLs` (preferred if the paths are distinctive):** exact, anchored patterns for the Hermes
  WebSocket/ticket (and other query-bearing) path(s), with `(\?.*)?$`, in the style of the health-core exclusions in
  `komodo/stacks/traefik/compose.yaml`. Read the exact paths from the Hermes dashboard source, don't guess them.
  These patterns are path-only, so they also exclude the same paths on every other host: list that in the PR. This
  still records non-ticket Hermes page views in Umami. If that's not acceptable, use B or C.

  `Komodo Deploy` runs `privacy_gate_check.py` against the **old live** Traefik before deploying traefik, so a gate
  that requires the new labels in the same change can never pass (bootstrap deadlock). Ship A in two separate
  Git → reviewed PR → approved merge → CI stages, with no bypass and no manual deployment:
  1. **Stage 1 (Hermes route absent):** add only the new exclusion labels to the traefik compose, with tests. The
     gate still requires only the old, known-live exclusions. After the CI deploy, verify the new exclusions are
     present in the running Traefik.
  2. **Stage 2 (this PR, after stage 1 is live and the phone LAN gate has passed):** extend `privacy_gate_check.py`
     so the new labels are required (positive/negative samples), and add the `hermes` route. Until then this PR stays
     draft and blocked.
- **B. Keep the ticket out of the URL:** if Hermes can send the WS ticket in a header or subprotocol instead of the
  query string, change that in Hermes (outside this repo). Analytics then only see paths.
- **C. Upstream/fork the feeder** with a host denylist and pin that version. Bigger change, separate PR.

## Rollout (after both gates pass)

All changes go Git → reviewed PR → approved merge → CI (`Komodo Deploy`). No manual Traefik/Komodo edits.

1. On the Hermes host (outside this repo), set `dashboard.public_url=https://hermes.ravil.space` **before** any HTTPS
   check, so the dashboard generates the right origin/redirect/WS URLs. Keep the password provider and the existing
   token as they are.
2. Before merging, run the privacy gate (CI runs it again before and after the traefik deploy). Without
   `--live-host`, the live half fails closed by design, so pass the Traefik host as in the script header:
   ```bash
   python3 .github/scripts/privacy_gate_check.py --source komodo/stacks/traefik/compose.yaml \
     --ssh-user <user> --live-host <traefik-host>
   python3 -m unittest discover -s .github/scripts -p 'test_*.py'
   ```
   CI runs only `test_vpn_gate.py`, so run the full suite (including `test_hermes_route.py`) locally.
3. Merge after approval; watch the `Komodo Deploy` run (pre-deploy privacy gate → traefik deploy → post-deploy gate).
4. Run the post-deploy privacy gate against the live host as well (`--ssh-user` / `--live-host`, see the script header).
5. Verify each item separately and record the result. None of them stands in for another:
   - `dig +short hermes.ravil.space` gives the WAN IP publicly and `192.168.1.166` on the LAN, and the cert is valid.
   - Anonymous: a protected API path over `https://hermes.ravil.space` returns `401` (not 200, not an OIDC redirect).
   - Password login sets the session cookie; a WS ticket can be fetched with it and the WebSocket connects via
     `wss://hermes.ravil.space`.
   - The existing token still works.
   - Traefik access log: requests show up with query strings dropped. Umami: no WS tickets recorded (whichever
     fix was chosen).
   - Phone on **cellular** (Wi-Fi off): log in, chat, then force a reconnect (toggle airplane mode, background the app)
     and confirm the chat resumes.

## Rollback

Revert the route commit via PR. Merging it redeploys traefik without the `hermes` router. Hermes on the LAN
(`192.168.1.65:9119`) is unaffected.
