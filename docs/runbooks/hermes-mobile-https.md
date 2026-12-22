# Runbook: Hermes over HTTPS with PocketID

`hermes.ravil.space` → Komodo Traefik (`websecure`, Cloudflare cert) → Hermes dashboard on `192.168.1.65:9119` (LXC 114).
Route: `hermes` in `komodo/stacks/traefik/dynamic/external.yml`; contract test: `.github/scripts/test_hermes_route.py`.

## Design

- **PocketID login happens inside Hermes** (its `self-hosted` OIDC provider), not in Traefik's `oidc-auth`. The app calls
  the API with its own credentials, and an interactive redirect in front of it would break those calls.
- **The route is public.** It was LAN only at first (PR #974), until PocketID login worked.
- **No password login through this hostname**: the router does not match `password-login`.
  Password login stays on `http://192.168.1.65:9119` for recovery.
- **Everyone PocketID admits owns this Hermes**: it has no user roles, and Hermes can run commands on its host. The PocketID
  client must be restricted to a group that contains only Ravil.

`HERMES_DASHBOARD_SESSION_TOKEN`, if set, keeps working through this hostname too. It must be long and
random, or unset.

## Setup

Never put passwords or tokens in this repo.

1. **Hermes version.** The app needs the native sign-in flow, which older releases lack (PyPI `0.19.0` has the OIDC
   provider but not this flow; `1.0.8` has both). `auth_flows` must contain `native_pkce`:

   ```bash
   curl -s http://192.168.1.65:9119/api/status | jq '{version, auth_required, auth_providers, auth_flows}'
   ```

2. **PocketID client** `Hermes`: public client with PKCE, so there is no secret to store. Callback URL
   `https://hermes.ravil.space/auth/callback`, **Allowed User Groups** only `ravil`.
3. **Hermes config** on LXC 114, `/home/claw/.hermes/config.yaml`, inside the existing `dashboard` block:

   ```yaml
   dashboard:
     public_url: https://hermes.ravil.space
     trusted_proxies: ["192.168.1.166"]
     oauth:
       provider: self-hosted
       self_hosted:
         issuer: https://pocketid.ravil.space
         client_id: 37b2806e-2d29-465c-9efd-10e1fbd116b1
   ```

   Then restart `hermes-dashboard.service` (a user unit of `claw`). `auth_providers` must now include `self-hosted`.
   These keys are for the standalone dashboard on port 9119. The newer gateway Webapp (port 9120) reads
   `webapp.public_url` instead.

With `public_url` set, browser pages opened by IP (`http://192.168.1.65:9119`) can sign in with the password, but Hermes
refuses their cookie writes with 403. Clients that send no `Origin` header are not affected. For a full browser
recovery session, unset `public_url` and restart.

## Checks

Done on the LAN on 2026-12-22, before the route was public:

- `hermes.ravil.space` resolves to `192.168.1.166`; `/login` returns 200, `/api/sessions` without login 401,
  `POST /auth/password-login` 404.
- `/auth/login` redirects to PocketID with the right client and callback. Ravil signed in.

Open, record each result:

- [ ] `HERMES_DASHBOARD_SESSION_TOKEN` is long and random, or unset. **Check before the route is public.**
- [ ] Android app: chat, and reconnect after the screen was off and the app was in the background.
- [ ] Phone on **cellular**: login, chat and reconnect work, and `POST /auth/password-login` returns 404.
- [ ] A PocketID user outside the `ravil` group is refused.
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

- **Close it to the internet:** revert the PR that made the route public. Its merge redeploys Traefik, and the route is
  LAN only again. In an emergency, stop `hermes-dashboard.service` first.
- **Remove PocketID login:** delete `public_url`, `trusted_proxies` and `oauth` from the `dashboard` block and restart the
  dashboard.

Keep the `ignoreURLs[3..5]` exclusions.
