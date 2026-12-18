# Runbook: Hermes dashboard over HTTPS (Android Direct)

`hermes.ravil.space` → Komodo Traefik (`websecure`, Cloudflare cert) → Hermes dashboard on `192.168.1.65:9119`.
Route: `hermes` router/service in `komodo/stacks/traefik/dynamic/external.yml`; contract test:
`.github/scripts/test_hermes_route.py`.

Auth is Hermes-native only: the built-in password provider plus the existing token, both kept. There is
deliberately no PocketID/OIDC and no Traefik BasicAuth on this router. That is the approved configuration choice
(keep a single, native auth layer the Android client is known to handle), not a proven limitation of every Android
client; the mobile app version has not been identified. Never put passwords, tokens, token hashes or local credential paths in this repo.

## Status: NOT deployable yet (PR #957 is a draft)

Merging the route to `main` deploys it (the traefik stack redeploys and the file provider picks the route up), so
PR #957 stays a **draft**, unmerged and without automerge, until the open items below are cleared and the operator
explicitly approves publication. Current state: the stage-1 exclusions (PR #958, merged as `252d706`) are deployed by
CI; the stage-2 gate change and the Hermes route in this PR are **not** merged or live. `dashboard.public_url` is
still **unset**.

Server-side gates (passed):

1. **Stage 1 live (PR #958):** merged and CI-deployed; the running Traefik has all six expected `ignoreURLs[0..5]`
   labels. The Umami positive-control smoke **passed** (`docs/runbooks/hermes-privacy-bootstrap.md`, step 2): with
   the same standard Android browser User-Agent, the ordinary control produced **1** event and the auth callback,
   `/api/ws` and file-ticket download requests produced **0** each. A separate ordinary control with the old custom
   User-Agent produced **0**, so acceptance depends on the User-Agent. All five requests returned `200`.
2. **Stage-2 gate green:** `privacy_gate_check.py` from this branch passes both its source and live halves (all six
   `ignoreURLs[0..5]` plus the accesslog drop flags) against the running Traefik since the #958 deploy (before it,
   SOURCE PASS / LIVE FAIL by design).
3. **Backend chat and reconnect (LAN, native auth):** a real end-to-end run against `http://192.168.1.65:9119`
   passed: password login → session cookie → WS ticket → `/api/ws` → `session.create` (profile `homelab`) →
   `prompt.submit` returned the exact reply `HERMES_MOBILE_OK`; the socket was closed, a new ticket fetched with the
   same cookie, `session.resume` kept the history, and a second prompt returned the exact reply `HERMES_RECONNECT_OK`.
   Both `message.complete` events had status `complete` and no `failure_reason`. Earlier backend checks (API 200 vs
   anonymous 401, WS ticket, authorized WS connect) also passed. This validates the server protocol only, **not**
   the Android app UI and not cellular.

Still open (not waived):

4. **Phone gate:** native Android **login over the LAN** is confirmed by Ravil. Chat and WebSocket reconnect **in the
   Android app UI** (screen off/on, app backgrounded) are **not** confirmed, on the LAN or through the public route,
   and nothing on cellular has been tested. The pre-publication phone gate still stands. The operator may decide to
   approve publishing first and finishing the phone UI check right after the HTTPS rollout (rollout step 6); that
   decision has **not** been made.
5. **Publication approval:** marking #957 ready and merging it needs explicit operator approval.

## Privacy: Umami analytics and Hermes URLs

The `websecure` entrypoint applies `crowdsec@docker,umami@docker` to every router, including file-provider ones, and a
router cannot opt out of entrypoint middlewares. The global Umami feeder (`traefik-umami-feeder` v1.4.0,
`createNewWebsites=true`) builds the tracked URL from `req.URL.String()` (path + query) and submits it from the
response writer (`WriteHeader`/`Write`, filtered by `shouldTrackStatus`). `Hijack` delegates to the underlying writer,
so a successful WebSocket upgrade may not produce a feed entry at all; a failed or non-upgraded handshake, and
ordinary HTTP requests, can be recorded. Hermes carries credentials and one-use tickets in some URLs (`?ticket=`,
`?token=`, OAuth `?code=&state=`, `?relay_ticket=`), and the native auth flow can put values in the query string. That is a
**potential** exposure risk; **no leak has been observed.** The access-log `queryparameters/headers defaultmode=drop`
flags only cover the Traefik access log; they do nothing for analytics. The plugin has no hostname denylist.

The approved fix is path-scoped `ignoreURLs` exclusions, shipped in two stages so CI never has to bypass its own gate
(`Komodo Deploy` runs `privacy_gate_check.py` against the **currently running** Traefik before it deploys traefik, so a
gate that required new labels in the same change that ships them could never pass):

1. **Stage 1, PR #958 (merged `252d706`, CI-deployed):** adds `ignoreURLs[3]` (auth: `/login`, `/auth/**`,
   `/api/auth/**`), `[4]` (exact WebSocket endpoints) and `[5]` (ticket helpers/redeem paths, `/api/relay/**`,
   `/api/plugins/**`) to `komodo/stacks/traefik/compose.yaml`, with `test_hermes_privacy.py`. No Hermes route.
   The required gate still checks only `[0..2]`. Path-only, so these paths are untracked on **every** hostname
   (accepted). Other Hermes pages and APIs (`/`, `/chat`, `/api/sessions`, ...) are still tracked as page views.
2. **Stage 2, this PR #957 (draft):** adds the `hermes` route and makes `privacy_gate_check.py` require
   `ignoreURLs[3]`, `[4]` and `[5]` **exactly**, in addition to `[0..2]`, in both halves:
   - **source:** each label in `services.traefik.labels` of the traefik compose must equal the expected pattern after
     Compose `$$` → `$`, and pass synthetic positive/negative URL samples. Missing, commented-out, tampered or
     too-broad values fail. Duplicate YAML keys fail.
   - **live:** the allowlisted extraction reads only the running state, the six `ignoreURLs[0..5]` labels (by exact key)
     and the accesslog drop/override/conflict/duplicate evidence of the running `traefik` container. It never prints
     raw `docker inspect`, env or logs. A stopped container, a label that is absent, empty or different, a lost
     query/header drop flag, duplicate keys, extraction errors or empty output fail closed.
   - The `--routers` check for health-core still accepts only the `[0..2]` paths; the Hermes exclusions do not widen it.
   - `test_hermes_privacy.py` still forbids any Hermes Komodo stack or Docker-label route, allows only the reviewed
     `hermes` file-provider router, and requires the gate to enforce all three exclusions while that route exists.

**Bootstrap (resolved):** before #958 was deployed the running Traefik had only `[0..2]` and this branch's live gate
failed by design; it now passes. Never make `[3..5]` optional or bypass the gate. Merge order:
#958 → CI deploy → verify live (labels and Umami smoke done) → this PR (after the phone gate or an explicit operator
decision on it, and publication approval).

## Rollout (later approved stage, after the open items clear)

All changes go Git → reviewed PR → approved merge → CI (`Komodo Deploy`). No manual Traefik/Komodo edits.

1. Confirm stage 1 (#958) is live and verified (done), and that the phone gate (app UI chat + reconnect) has passed,
   or that the operator has explicitly approved finishing it after the rollout (step 6). Do not assume either.
2. Run the stage-2 privacy gate from this branch; both halves must pass. Without `--live-host`, the live half fails
   closed by design, so pass the Traefik host as in the script header:
   ```bash
   python3 .github/scripts/privacy_gate_check.py --source komodo/stacks/traefik/compose.yaml \
     --ssh-user <user> --live-host <traefik-host>
   python3 -m unittest discover -s .github/scripts -p 'test_*.py'
   ```
   CI runs only `test_vpn_gate.py`, so run the full suite locally.
3. Only in this approved rollout stage, on the Hermes host (outside this repo), set
   `dashboard.public_url=https://hermes.ravil.space` **before** any HTTPS check, so the dashboard generates the right
   origin/redirect/WS URLs. It is **unset** today; do not set it earlier. Keep the password provider and the existing
   token as they are.
4. Mark #957 ready, merge after approval, and watch the `Komodo Deploy` run (pre-deploy privacy gate → traefik deploy
   → post-deploy gate).
5. Run the post-deploy privacy gate against the live host as well (`--ssh-user` / `--live-host`).
6. Verify each item separately and record the result. None of them stands in for another:
   - `dig +short hermes.ravil.space` gives the WAN IP publicly and `192.168.1.166` on the LAN, and the cert is valid.
   - Anonymous: a protected API path over `https://hermes.ravil.space` returns `401` (not 200, not an OIDC redirect).
   - Password login sets the session cookie; a WS ticket can be fetched with it and the WebSocket connects via
     `wss://hermes.ravil.space`.
   - The existing token still works.
   - Traefik access log: requests show up with query strings dropped. Umami: no auth, WS or ticket URLs recorded;
     ordinary pages still tracked.
   - Phone on **cellular** (Wi-Fi off): log in, chat, then force a reconnect (toggle airplane mode, background the app)
     and confirm the chat resumes in the app UI. This is the final phone UI/cellular end-to-end check and is pending;
     the LAN backend run does not stand in for it.

## Rollback

Revert the route commit via PR. Merging it redeploys traefik without the `hermes` router. Hermes on the LAN
(`192.168.1.65:9119`) is unaffected. Keep the `[3..5]` exclusions and their gate requirement; removing them is a
separate reviewed change.
