# Runbook: Hermes over HTTPS with PocketID

`hermes.ravil.space` → Komodo Traefik (`websecure`, Cloudflare cert) → Hermes dashboard on `192.168.1.65:9119` (LXC 114).
Route: `hermes` in `komodo/stacks/traefik/dynamic/external.yml`; contract test: `.github/scripts/test_hermes_route.py`.

## Design

- **PocketID login happens inside Hermes** (its `self-hosted` OIDC provider), not in Traefik's `oidc-auth`. The app calls
  the API with its own credentials, and an interactive redirect in front of it would break those calls.
- **Phase 1 (current route): LAN only.** The router matches only clients in `192.168.1.0/24`, except the UniFi gateway
  `192.168.1.1`, so hairpinned or masqueraded traffic never counts as LAN. Everyone else gets Traefik's 404.
- **Phase 2: internet.** A separate PR drops the two `ClientIP` matchers. It needs Ravil's explicit approval and all of
  the phase 1 checks below.
- **No password login through this hostname**, in either phase: the router does not match `password-login`.
  Password login stays on `http://192.168.1.65:9119` for recovery.
- **Everyone PocketID admits owns this Hermes**: it has no user roles, and Hermes can run commands on its host. The PocketID
  client must be restricted to a group that contains only Ravil.

`HERMES_DASHBOARD_SESSION_TOKEN`, if set, keeps working through this hostname too. Before phase 2, make sure it is
long and random, or unset it.

## Phase 1 setup

Never put the client secret, passwords or tokens in this repo.

1. **Check the Hermes version.** The app needs the native sign-in flow, which older releases lack (PyPI `0.19.0` has the
   OIDC provider but not this flow):

   ```bash
   curl -s http://192.168.1.65:9119/api/status | jq '{version, auth_required, auth_providers, auth_flows}'
   ```

   `auth_flows` must contain `native_pkce`. If it doesn't, update Hermes first.
2. **Create the PocketID client** at `https://pocketid.ravil.space`: name `Hermes`, callback URL
   `https://hermes.ravil.space/auth/callback`, PKCE on, not a public client. Set **Allowed User Groups** to a group with
   only Ravil in it.
3. **Merge the route PR** and wait for `Komodo Deploy`. On its own this only adds a LAN hostname.
4. **Configure Hermes** on LXC 114. In `~/.hermes/config.yaml`, merged into the existing `dashboard` block:

   ```yaml
   dashboard:
     public_url: https://hermes.ravil.space
     trusted_proxies: ["192.168.1.166"]
     oauth:
       provider: self-hosted
       self_hosted:
         issuer: https://pocketid.ravil.space
         client_id: <client id from PocketID>
   ```

   In `~/.hermes/.env`: `HERMES_DASHBOARD_OIDC_CLIENT_SECRET=<client secret from PocketID>`. Restart the dashboard.
   These keys are for the standalone dashboard on port 9119. If this Hermes serves the newer gateway Webapp
   (port 9120), it reads `webapp.public_url` instead, and the route's port has to change too.
5. Repeat step 1: `auth_providers` must now include `self-hosted`.

With `public_url` set, browser pages opened by IP (`http://192.168.1.65:9119`) can sign in with the password, but Hermes
refuses their cookie writes with 403. Clients that send no `Origin` header are not affected. For a full browser
recovery session, unset `public_url` and restart.

## Phase 1 checks

Record each result; none stands in for another.

- [ ] Phone on **cellular**: `https://hermes.ravil.space` returns 404.
- [ ] LAN: `dig +short hermes.ravil.space` gives `192.168.1.166`, the certificate is valid, and `/api/sessions` without
      login returns 401.
- [ ] LAN: `POST https://hermes.ravil.space/auth/password-login` returns 404.
- [ ] Browser: PocketID login works. A PocketID user outside the group is refused.
- [ ] Android app on Wi-Fi: PocketID login, chat, and reconnect after the screen was off and the app was in the background.
- [ ] Android app still works the next day without a new login (token refresh).
- [ ] Umami shows no auth, WebSocket or ticket URLs (`hermes-privacy-bootstrap.md`).

Known app problems, as of 2026-12-22:

- Official app 1.0.0: Android can freeze it while the browser is open, so the login never returns to the app
  ([hermes-agent#171847](https://github.com/NousResearch/hermes-agent/issues/171847), open on 2026-12-17). Try exempting it
  from battery optimization.
- `Hy4ri/hermes-mobile` 3.6.2 failed OIDC login with 401; its reporter says 4.5.1 fixed it
  ([hermes-agent#167466](https://github.com/NousResearch/hermes-agent/issues/167466)).

If the app cannot log in through PocketID, do not reopen password login on this hostname: use a VPN to the LAN instead.

## Privacy gate

Hermes carries credentials and one-use tickets in some URLs. Umami must not record them, so `ignoreURLs[3..5]` exclude
those paths (`hermes-privacy-bootstrap.md`). `privacy_gate_check.py` requires them, in the compose and in the running
Traefik, before every traefik deploy. Never make them optional while the route exists. They do not widen what
`--routers` accepts for health-core.

## Rollback

Revert the route PR; its merge redeploys Traefik without the router. On the Hermes host remove `public_url` and the
`oauth` block and restart. Keep the `ignoreURLs[3..5]` exclusions.
