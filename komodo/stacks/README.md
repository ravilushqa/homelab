# Docker Stacks (Komodo)

Compose files for services managed by [Komodo](https://komo.do).

## Deployment

Komodo pulls these compose files from git and deploys them automatically.
Secrets are stored in Komodo Variables/Secrets — never in this repo.

## Required Secrets in Komodo

### traefik
- `ACME_EMAIL`
- `CF_DNS_API_TOKEN`
- `TRAEFIK_OIDC_CLIENT_ID`
- `TRAEFIK_OIDC_CLIENT_SECRET`
- `OIDC_SECRET`

### paperless-ngx
- `PAPERLESS_DB_PASSWORD`
- `PAPERLESS_SECRET_KEY`
- `PAPERLESS_OIDC_CLIENT_ID`
- `PAPERLESS_OIDC_CLIENT_SECRET`
- `PAPERLESS_API_TOKEN`
- `PAPERLESS_GPT_OPENAI_KEY` (also used by the built-in Paperless AI)
- `PAPERLESS_MCP_OIDC_CLIENT_ID`, `PAPERLESS_MCP_OIDC_CLIENT_SECRET` (Pocket ID client, see `paperless-ngx/README.md`)
- `PAPERLESS_MCP_OIDC_JWT_SIGNING_KEY` (new, random, ≥ 32 chars: `openssl rand -hex 32`; changing it signs Claude out)

The `paperless-gpt-password-watchdog` sidecar scans documents tagged with
`paperless-gpt-ocr-auto` every 15 minutes. When it detects a password-protected
PDF, it removes only that auto-OCR tag so Paperless GPT does not block on it.

### bytestash
- `BYTESTASH_JWT_SECRET`
- `BYTESTASH_OIDC_CLIENT_ID`
- `BYTESTASH_OIDC_CLIENT_SECRET`

### miniflux
- `MINIFLUX_DB_PASSWORD`
- `MINIFLUX_ADMIN_USERNAME`
- `MINIFLUX_ADMIN_PASSWORD`
- `MINIFLUX_OIDC_CLIENT_ID`
- `MINIFLUX_OIDC_CLIENT_SECRET`

### karakeep
- `KARAKEEP_NEXTAUTH_SECRET`
- `KARAKEEP_MEILI_MASTER_KEY`
- `KARAKEEP_OIDC_CLIENT_ID`
- `KARAKEEP_OIDC_CLIENT_SECRET`
- `KARAKEEP_OPENAI_API_KEY`

### n8n
- `N8N_DB_HOST`
- `N8N_DB_PASSWORD`

### your_spotify
- `SPOTIFY_CLIENT_ID`
- `SPOTIFY_CLIENT_SECRET`

### umami
- `UMAMI_DB_PASSWORD`
- `UMAMI_APP_SECRET`

### grafana-lgtm
- `GF_ADMIN_PASSWORD`

### guest-door-access
- `GUEST_DOOR_HA_TOKEN`
- `GUEST_DOOR_ACCESS_TOKEN`
- `GUEST_DOOR_PIN` (required)

### health-core
- `HEALTH_CORE_DB_PASSWORD` (new, random; URL-safe, it goes into the Postgres URL)
- `HEALTH_CORE_INGEST_TOKEN` (the HC Webhook app's `X-Health-Token`; ≥ 32 chars)
- `HEALTH_CORE_READ_TOKEN` (new, random, ≥ 32 chars)
- `HEALTH_CORE_AGENT_TOKEN` (new, random, ≥ 32 chars; the agent's MCP token, logs meals in auto-confirm mode)
- `HEALTH_CORE_NUTRITION_TOKEN` (new, random, ≥ 32 chars; the nutrition app's `X-Nutrition-Token` after cutover)
- The image is private on GHCR: `docker login ghcr.io` on the Komodo host with a `read:packages` token
