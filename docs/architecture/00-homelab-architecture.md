# Homelab Architecture Snapshot

This document is the current end-to-end view of Ravil's homelab: network edge, Proxmox, Kubernetes, Komodo/Docker, ingress, storage, observability, and operational flows.

It combines infrastructure-as-code from this repository with a point-in-time live discovery of UniFi, Proxmox, Kubernetes, and the Komodo Docker host.

## Snapshot metadata

- **Snapshot date:** 2026-10-25
- **Primary domain:** `ravil.space`
- **Home network:** UniFi-managed LAN behind a UniFi Express gateway
- **Virtualization:** Proxmox VE cluster `cluster01`
- **Kubernetes:** Talos sandbox cluster on Proxmox VMs, **parked** since 2026-10-25 (`k8s_enabled = false`, VMs 101/102 destroyed;
  code kept, see [bootstrap](../runbooks/bootstrap.md) to bring it back). Sections below describe it when enabled
- **Docker platform:** Komodo-managed Docker Compose host
- **IaC sources:** `terraform/`, `k8s/`, `komodo/stacks/`, `komodo/stacks.toml`
- **Live sources used:** UniFi API, Proxmox API, Kubernetes API, Docker on `komodo`

Exact IP addresses and service inventories below are operationally useful, but they are still a snapshot. Treat the repository as the source of truth for desired state and live APIs as the source of truth for current state.

## Topology diagram

- Standalone rendered diagram: [`../diagrams/network/homelab-network.html`](../diagrams/network/homelab-network.html)
- Mermaid source is included below for GitHub rendering.

```mermaid
flowchart TB
  Internet((Internet))
  DNS[Cloudflare DNS<br/>DDNS from K8s]
  Modem[Telekom Glasfaser-Modem 2]
  UniFi[UniFi Express<br/>PPPoE, VLAN 7<br/>192.168.1.1]
  PiHole[Pi-hole LXC 110<br/>split DNS]
  PVE[Proxmox pve01<br/>192.168.1.100]
  Traefik[Komodo Traefik<br/>LXC 122, 192.168.1.166]
  DockerStacks[Komodo stacks<br/>Immich, Paperless, n8n, ...]
  LanBackends[LAN backends<br/>HA, Proxmox, PBS]
  K8sGW[Cilium Gateway<br/>192.168.1.222:443]
  Talos[Talos VMs 101/102<br/>192.168.1.210-211]
  K8sApps[K8s infra<br/>ArgoCD, cert-manager, ...]
  Storage[(raid1 ZFS, nvme-thin,<br/>PBS, SMB)]
  Auth[PocketID OIDC]

  Internet --> Modem --> UniFi
  DNS -.->|"resolves *.ravil.space"| Internet
  UniFi -->|443 port forward| Traefik
  PiHole -.->|"LAN: *.ravil.space"| Traefik
  Traefik -->|HTTP routes| DockerStacks
  Traefik -->|file provider| LanBackends
  Traefik -->|K8s SNI TLS passthrough| K8sGW
  K8sGW --> K8sApps
  Talos --- K8sApps
  PVE --> Traefik
  PVE --> Talos
  PVE --> PiHole
  PVE --> Storage
  Auth -. forward auth / OIDC .-> DockerStacks
  Auth -. oauth2-proxy .-> K8sApps
```

## Network and edge

### UniFi gateway

- **Gateway:** UniFi Express (`UX`)
- **Hostname:** `UniFi-Express`
- **Firmware:** `4.0.15`
- **Network app:** `9.0.118`
- **ISP:** Deutsche Telekom AG
- **Timezone:** Europe/Berlin
- **WAN:** PPPoE directly to Telekom FTTH (VLAN 7, MTU 1492) via the Telekom Glasfaser-Modem 2; no Speedport, no double NAT.
  Public IPv4 is dynamic, the Komodo `cloudflare-ddns` stack keeps `*.ravil.space` pointed at it. IPv6 disabled.
- **LAN IP on gateway:** `192.168.1.1`
- **Configuration counts:**
  - LAN configurations: 3
  - WAN configurations: 1
  - Wi-Fi configurations: 4
  - Gateway devices: 1
  - Total UniFi devices: 1
- **Clients observed:**
  - Wi-Fi clients: 12
  - Wired clients: 8
  - Guest clients: 0
- **Health observed:**
  - WAN uptime: 100%
  - Offline devices: 0
  - Offline gateway/wired/Wi-Fi devices: 0
  - Critical notifications: 0
- **Threat inspection:** inspection off, IDS/IPS disabled

### LAN roles

- `192.168.1.1` — UniFi Express gateway
- `192.168.1.2` — `fileserver` LXC
- `192.168.1.3` — Pi-hole LXC
- `192.168.1.100` — Proxmox node `pve01`
- `192.168.1.166` — Komodo Docker host LXC
- `192.168.1.210` — Talos control-plane node observed from Kubernetes pods
- `192.168.1.211` — Talos worker node observed from Kubernetes pods
- `192.168.1.221` — Kubernetes `tls-passthrough` Gateway
- `192.168.1.222` — Kubernetes `external` Gateway, HTTPS target used by the Komodo Traefik passthrough

### DNS and public access

The public namespace is `*.ravil.space`.

- Cloudflare DNS points public service names at the homelab edge.
- The Komodo `cloudflare-ddns` stack keeps the `*.ravil.space` A record aligned with WAN changes.
- Pi-hole exists as a Proxmox LXC for LAN DNS/ad-blocking.
- Split DNS: Pi-hole answers `*.ravil.space` with `192.168.1.166` (`misc.dnsmasq_lines = ["address=/*.ravil.space/192.168.1.166"]`),
  so LAN clients reach the Komodo Traefik directly (K8s hostnames included, via the SNI passthrough) instead of hairpinning
  through the router. The apex `ravil.space` and its MX still resolve publicly; AAAA and TXT for subdomains return empty.
- Local names (`.lan`): static hosts (pve01, komodo, pbs, homeassistant, talos-*, ...) are `dns.hosts` entries in Pi-hole
  (`expandHosts` adds `.lan`); everything else, plus reverse lookups for `192.168.1.0/24`, is conditionally forwarded to
  UniFi (`dns.revServers = ["true,192.168.1.0/24,192.168.1.1,lan"]`), which knows DHCP client hostnames.
- External HTTPS (port 443, forwarded by the router) enters the homelab at the Komodo Traefik on `192.168.1.166`.

## Ingress and TLS routing

A single Traefik (the Komodo `traefik` stack) receives all external HTTPS. The router forwards `443/tcp` to `192.168.1.166`.
Until 2026-10 a separate edge Traefik LXC (`108`) did SNI passthrough in front of it; it was removed.

### Kubernetes hostnames (TLS passthrough)

`komodo/stacks/traefik/dynamic/external.yml` has a `tcp:` router `k8s` that matches the Kubernetes-served hostnames by
`HostSNI` and passes the TLS connection through, untouched, to the Cilium gateway at `192.168.1.222:443`
(cert-manager certificates). TCP routers are matched before the HTTP routers, so every other hostname is handled by
the HTTP routes below.

Kubernetes SNI hostnames currently routed:

- `argocd.ravil.space`

Operational rule:

- Add a new Kubernetes-served hostname to the `k8s` TCP router in `komodo/stacks/traefik/dynamic/external.yml`.
- Add a new Komodo-served hostname only to the stack labels.

### Komodo Traefik container

- **Host:** Komodo LXC `122`, `192.168.1.166`
- **Stack source:** `komodo/stacks/traefik/compose.yaml`
- **Role:** the only public entry point: HTTP reverse proxy for Docker Compose stacks and LAN backends, TLS passthrough for K8s
- **TLS:** Cloudflare resolver configured in the stack
- **Auth:** OIDC forward-auth middleware backed by PocketID for protected public apps
- **Blocking:** CrowdSec (in the same stack) reads Traefik's access log from Docker and bans scanners; the
  `crowdsec@docker` bouncer middleware runs first on every `websecure` route and returns 403 for banned IPs
  (local decisions + community blocklist). It fails open, and LAN/Docker ranges are never banned.
  One parser whitelist (`traefik/crowdsec/vova-medcenter-login-whitelist.yaml`) drops only vova-medcenter's
  failed logins (`POST` `401` on exactly `/api/v1/auth/login`), so wrong passwords don't ban its users; tested
  against the real CrowdSec image by `.github/scripts/test_crowdsec_whitelist.py`.
  Bouncer key: Komodo secret `CROWDSEC_BOUNCER_KEY`. Inspect with `docker exec crowdsec cscli decisions list` / `cscli alerts list`

### Kubernetes Gateway API

- **Gateway manifests:** `k8s/infra/network/gateway/`
- **Gateway target used by Komodo Traefik passthrough:** `192.168.1.222:443`
- **CNI/LB:** Cilium with Gateway API support
- **TLS:** cert-manager manages certificates; wildcard cert resources live under gateway manifests

## Proxmox platform

### Cluster

- **Cluster:** `cluster01`
- **Quorum:** yes
- **Node count:** 1
- **Node:** `pve01`
- **Node IP:** `192.168.1.100`
- **Node status:** online
- **Capacity observed:**
  - CPU: 6 cores
  - RAM: about 32 GiB

### Guests

Running VMs:

- `101` — `talos-cp-01`, Talos Kubernetes control-plane, Terraform-managed (absent while parked)
- `102` — `talos-worker-01`, Talos Kubernetes worker, Terraform-managed (absent while parked)
- `105` — `haos12.4`, Home Assistant OS

Running LXCs:

- `103` — `proxmox-backup-server`, backup service
- `104` — `pocketid`, stopped; migrated to the Komodo `pocketid` stack
- `106` — `changedetection`, stopped; migrated to the Komodo `changedetection` stack
- `110` — `pihole`, LAN DNS/ad-blocking
- `112` — `prometheus-pve-exporter`, Proxmox metrics exporter
- `114` — `hermes`, Hermes Agent host/services
- `117` — `fileserver`, LAN file services
- `122` — `komodo`, Docker/Komodo host at `192.168.1.166`
- `125` — `vless-gateway`, sing-box/VLESS gateway

Terraform manages the LXCs in `var.lxc` (`terraform/homelab.auto.tfvars`): 103, 110, 112, 117, 122.
They have `prevent_destroy`: a plan that would destroy or replace one (e.g. a mount point that
differs from the host, which forces replacement) fails instead of applying.
`hermes` (114) and `vless-gateway` (125) are intentionally unmanaged.
Hermes settings for Agent Hub are applied by hand from `docs/runbooks/hermes-agent-hub.md`.

### Storage

- `raid1`
  - Type: ZFS pool
  - Capacity observed: about 11.85 TB
  - Content: VM images and container root filesystems
- `nvme-thin`
  - Type: LVM-thin
  - Capacity observed: about 980 GB
  - Content: VM images and container root filesystems
- `local`
  - Type: directory
  - Content: backups, templates, snippets, ISOs
- `local-lvm`
  - Type: LVM-thin
  - Content: VM images and container root filesystems
- `pbs-s3-blackbaze`
  - Type: Proxmox Backup Server storage
  - Content: backups
- `smb`
  - Type: CIFS
  - Capacity observed: about 1 TB
  - Content: backups and images

## Kubernetes platform

### Cluster shape

- **OS:** Talos Linux v1.11, Kubernetes v1.34
- **Control plane:** `talos-cp-01`, observed at `192.168.1.210`
- **Worker:** `talos-worker-01`, observed at `192.168.1.211`
- **IaC source:** Terraform modules `terraform/modules/{proxmox,talos}/`, gated by `var.k8s_enabled`
- **Manifests:** `k8s/`
- **GitOps:** ArgoCD. `k8s/infra/argocd/applications/infrastructure.yaml` syncs crds, cilium, cert-manager, gateway and ddns;
  the `internal-apps` ApplicationSet syncs every directory in `k8s/apps/internal/`. Proxmox CSI and sealed-secrets are
  installed by Terraform (Helm).

### Core infrastructure namespaces

- `argocd` — GitOps controller and UI
- `cert-manager` — certificate automation
- `cilium-secrets` and `kube-system` — Cilium/eBPF networking and Hubble
- `csi-proxmox` — Proxmox CSI controller and node plugin
- `gateway` — Gateway API resources
- `sealed-secrets` — encrypted Kubernetes secrets controller
- `kubelet-serving-cert-approver` — approves kubelet serving certificates (Talos)

### Kubernetes app inventory

`k8s/apps/internal/` is empty: the last apps (Glance, IT Tools, iSponsorBlockTV) moved to Komodo stacks in 2026-10,
Inbox Zero and the Kubernetes Dozzle were removed. The cluster only runs its own infrastructure and ArgoCD.

Home Assistant (`ha.ravil.space`) is routed by Komodo's Traefik (`traefik/dynamic/external.yml`), PocketID (`pocketid.ravil.space`) by the Komodo `pocketid` stack, Grafana (`grafana.ravil.space`) by the Komodo `grafana-lgtm` stack, and Change Detection (`changedetection.ravil.space`) by the Komodo `changedetection` stack, not Kubernetes.

## Komodo and Docker platform

### Host

- **Proxmox guest:** LXC `122`, name `komodo`
- **LAN IP:** `192.168.1.166`
- **Role:** Docker Compose stack host and Komodo control plane/periphery
- **Stack definitions:** `komodo/stacks/<stack>/compose.yaml`
- **Komodo inventory:** `komodo/stacks.toml`

### Routing model

- The router forwards `443/tcp` straight to `192.168.1.166`.
- The Docker Traefik container terminates TLS and routes by Docker labels.
- Most public apps are protected either by Traefik OIDC middleware or by their native auth.

### Docker stack inventory

Application stacks:

- `audiobooks-arr` — Audiobookshelf (audiobook server at `audiobooks.ravil.space`, native OIDC; reads the SMB library `/mnt/audiobooks` and finished downloads from `/mnt/torrents/audiobooks`), AudioBookRequest (`abr.ravil.space`), Questarr (games *arr at `games.ravil.space`: IGDB search, grabs through Prowlarr into qBittorrent category `games`, no import), Prowlarr (`prowlarr.ravil.space`; a custom Cardigann definition for love-games1.net, queried only through xray via a Prowlarr indexer proxy), FlareSolverr (Cloudflare challenge solver reachable only by Prowlarr, no route) and qBittorrent (`qbit.ravil.space`); torrent traffic leaves only through an xray VLESS client (qBittorrent is on an internal-only network); downloads (audiobooks, games) go to `/mnt/torrents`, the fileserver's SMB-shared raid1 subvol; the `VPN Gate` check (PRs and before deploy) and qBittorrent's `vpn-guard.sh` entrypoint (refuses to start with a route out) keep it that way
- `bytestash` — snippet manager at `bytestash.ravil.space`
- `call-agent` — AI phone calls on the owner's behalf at `calls.ravil.space` (Go + Gemini Live, built on the host from
  `komodo/stacks/call-agent/`; signs in at PocketID itself, owner only). The `phone` compose profile adds an Asterisk
  that registers at `tel.t-online.de` (outbound only, no published ports); off until the Telekom secrets exist
- `changedetection` — website change monitoring at `changedetection.ravil.space` (migrated from LXC 106)
- `cloudflare-ddns` — keeps `*.ravil.space` on the dynamic public IPv4 (reuses the Traefik ACME token `CF_DNS_API_TOKEN`)
- `deeptutor` — DeepTutor AI tutor at `deeptutor.ravil.space` (OpenRouter models)
- `dozzle` — Docker log viewer at `dozzle.ravil.space`
- `glance` — personal dashboard at `glance.ravil.space`
- `free-games-claimer` — free games claimer noVNC UI at `fgc.ravil.space`
- `guest-door-access` — guest door access app at `guest-access.ravil.space` (currently scaled to 0)
- `isponsorblocktv` — SponsorBlock for YouTube on TVs, no hostname (config in `komodo/stacks/isponsorblocktv/config.json`)
- `it-tools` — utility toolbox at `it-tools.ravil.space`
- `immich` — photo management at `immich.ravil.space`
- `karakeep` — bookmarks/read-it-later at `karakeep.ravil.space`
- `llm-council` — multi-model OpenRouter web app at `llm-council.ravil.space`
- `mattermost` — team messaging at `mattermost.ravil.space`
- `miniflux` — RSS reader at `miniflux.ravil.space`
- `n8n` — workflow automation at `n8n.ravil.space`
- `nextflux` — Miniflux frontend at `nextflux.ravil.space`
- `ntfy` — push notifications at `ntfy.ravil.space`
- `openhands` — AI coding environment at `openhands.ravil.space`
- `paperless-ngx` — document management at `paperless.ravil.space`; built-in AI suggestions and chat (LLM via OpenRouter, local embeddings); duplicate files are rejected on import; background tasks may run up to 4 h for the LLM index build
- `paperless-gpt` — AI assistant for Paperless at `paperless-gpt.ravil.space`
- `paperless-mcp` — MCP server for Paperless (service of the `paperless-ngx` stack) at `paperless-mcp.ravil.space/mcp`, used by Claude
  as a claude.ai custom connector. Reads and changes documents as the non-admin Paperless user `claude-mcp`, which the
  `paperless-mcp-access` service creates and shares all documents with; no `oidc-auth` middleware: it runs its own
  OAuth flow with sign-in at PocketID. `/mcp`, token, registration and discovery routes accept only Anthropic's connector IP ranges;
  the consent and callback pages are public
- `rsshub` — RSS generator at `rsshub.ravil.space`
- `umami` — web analytics at `umami.ravil.space`
- `your_spotify` — Spotify stats at `spotify.ravil.space` and API at `spotify-server.ravil.space`

Platform/support stacks:

- `traefik` — Docker reverse proxy, OIDC middleware integration and CrowdSec (scanner bans); `traefik/dynamic/external.yml` also routes
  to non-Docker backends: Home Assistant (`ha`, → `192.168.1.153:8123`), Proxmox VE (`proxmox`, OIDC, → `192.168.1.100:8006`),
  and PBS (`pbs`, OIDC, → `192.168.1.121:8007`). The Hermes dashboard (`hermes`, → `192.168.1.65:9119`)
  is public, with PocketID login inside Hermes and no password login through Traefik: `docs/runbooks/hermes-mobile-https.md`
- `health-core` — Go core of the health agent (`ravilushqa/health-agent`); replaced `health-connect-bridge` on the Hermes LXC
  (retired, no longer routed). Public only exact routes on `health-core.ravil.space` (no OIDC, pre-shared tokens):
  `POST /ingest/health-connect` (`X-Health-Token`, HC Webhook app), `GET /nutrition/queue` and
  `POST /nutrition/ack` (`X-Nutrition-Token`, nutrition app), `POST /nutrition/meals[/cancel]` (same token, the app's own meal Save / Undo, `HEALTH_CORE_APP_MEALS`), and the app's other exact `/nutrition/...` routes (same token: goals, usual meals, coach conversation and memory, Hevy integration, workouts; all of `/nutrition/` is excluded from Umami); the owner's Claude connector at `/nutrition/mcp` (MCP; PocketID access tokens of the `health-core-claude` client only, routed for Anthropic's addresses only; meals are logged without a button); read API/MCP (`/v1/...`) LAN-only on `komodo.lan:8078`, with PostgreSQL; deployed continuously: `.github/workflows/health-core-autodeploy.yaml` (every 5 min on the homelab runner) pulls the `:main` image tag through Komodo and redeploys the service when it moved (Komodo's own `auto_update` runs only daily at 03:00; a `sha-<commit>` tag holds a version).
  The kitchen reads `todo.produkty_doma` via `GET /nutrition/kitchen` and shows recipes with
  `POST /nutrition/kitchen/recipe` via Home Assistant. Set the Komodo secret
  `HEALTH_CORE_HOMEASSISTANT_TOKEN` before deployment. With the LAN URL set, a missing token prevents startup.
  Meals: auto-confirm mode (`HEALTH_CORE_MEAL_AUTOCONFIRM`, no Telegram bot): the agent token logs meals over MCP without a
  confirmation step; the nutrition app polls health-core and writes them to Health Connect, with a meal type
  (breakfast/lunch/dinner/snack, given by the agent or inferred from the local start time)
- `still-relay` — cloud hub of the Still focus app (`ravilushqa/still`, `relay/`): one focus watch shared by the phone, the Mac
  agent and the browser extension. Public only `/v1/` on `still.ravil.space` (no OIDC, bearer token checked against
  `STILL_RELAY_TOKEN_DIGESTS`, SSE at `/v1/events`); state in the `data` volume; image tag pinned (`auto_update = false`)
- `wedding` — static wedding invitation site at `wedding.ravil.space` (nginx image `ghcr.io/ravilushqa/tanya-ravil-wedding:latest`,
  built from the private repo on every push; public, no OIDC; `auto_update = true`)
- `grafana-lgtm` — local LGTM observability stack plus cAdvisor and Docker socket proxy
- `github-runner` — ephemeral self-hosted GitHub Actions runner
- `pocketid` — PocketID OIDC provider at `pocketid.ravil.space` (migrated from LXC `104`)
- `agent-hub` — hub for tasks and shared memory between AI agents, SQLite; calls the Hermes API server. LAN agents use static tokens on `komodo.lan:8093`; `hub.ravil.space` (only `/mcp` and OAuth resource metadata) accepts only PocketID access tokens, from any address (Claude app and Muse; setup of Muse in `docs/runbooks/agent-hub-muse.md`). Reaches dot through comments on a pull request of the private `agent-hub-mailbox` repository (`docs/runbooks/agent-hub-dot.md`). Wakes Claude through the API trigger of the `Agent Hub inbox` routine, whose only connector must be Agent Hub. Nightly memory sync at 23:30 Europe/Berlin; it also asks dot what it learned and sends dot, Hermes and Muse what the others recorded. `actions` in its config says which agent may send actions to which (Claude and Hermes may; Muse and dot may not; dot cannot receive them), delivered without approval; `docker exec agent-hub /agent-hub -config /etc/agent-hub/config.json actions` prints the log
- `honcho` — LAN-only memory backend API on `komodo.lan:8077`, with PostgreSQL/pgvector and Redis
- `komodo-core`, `komodo-periphery`, `komodo-mongo` — Komodo itself, present on the Docker host

## Identity and access

### PocketID

PocketID is the central OIDC identity provider for user-facing services.

It runs as the Komodo `pocketid` stack (data in the `pocketid_data` volume) at `pocketid.ravil.space`,
and is referenced by the Traefik `oidc-auth` middleware, Komodo, Proxmox/PBS SSO, Hermes and the K8s oauth2-proxy.

### Auth patterns

- **Docker/Komodo public services:** usually protected by Traefik `oidc-auth@docker` middleware unless they have acceptable native auth.
- **Kubernetes services:** use Gateway API routes and, where needed, oauth2-proxy or service-native auth.
- **Machine/API clients:** may require password/API-token auth even when the browser UI uses OIDC.

## Certificates and secrets

- **Public TLS:** Cloudflare DNS and ACME automation.
- **Kubernetes certificates:** cert-manager resources in `k8s/infra/security/cert-manager/` and Gateway cert resources in `k8s/infra/network/gateway/`.
- **Kubernetes secrets:** Sealed Secrets committed to Git as encrypted manifests.
- **Docker/Komodo secrets:** Komodo variables/secrets, referenced from Compose with `[[SECRET_NAME]]` placeholders or `.env` files next to stack compose files.
- **Terraform secrets:** passed through environment variables and Terraform Cloud/remote state mechanisms; do not commit plaintext secrets.

## Observability

### Kubernetes

- Cilium and Hubble provide network visibility.
- Metrics Server is installed by the Talos control-plane config (`extraManifests`).
- There is no in-cluster metrics/log shipping; the Terraform `monitoring` module is gone.

### Proxmox

- `prometheus-pve-exporter` LXC exports Proxmox metrics.
- Proxmox API is available for live inventory and status checks.
- PBS and storage backends provide backup state.

### Grafana Cloud

- Alloy runs on `pve01` (systemd `alloy`). Its pipelines come from Grafana Cloud Fleet Management (`remotecfg`):
  Docker logs of every Komodo container (`job="integrations/docker"`, label `container`, read via
  `docker-socket-proxy` on `192.168.1.166:2375`), Proxmox metrics and Alloy self-monitoring (`job="integrations/alloy"`).
- `/etc/alloy/config.alloy` on `pve01` additionally holds local pipelines that are not in Fleet Management, e.g. the
  CrowdSec scrape (`grafana-cloud/crowdsec.alloy`, metrics on `komodo.lan:6060`, `job="crowdsec"`) and the Traefik
  scrape (`grafana-cloud/traefik.alloy`, metrics on `komodo.lan:8081`, `job="traefik"`, per-service labels only).
- Dashboards kept in git: `grafana-cloud/` (e.g. `crowdsec-dashboard.json`, uid `crowdsec-homelab`).
- Alerts are Grafana-managed rules in the `alerts` folder (uid `f8sl7f`) sent to the `Botya` Telegram contact point.
  `grafana-cloud/traefik-alerts.json` is the `traefik` rule group (certificate expiry, per-service 5xx ratio without 501, missing
  scrape), applied with `PUT /api/v1/provisioning/folder/f8sl7f/rule-groups/traefik` and `X-Disable-Provenance: true`
  so the rules stay editable in the UI.

### Docker/Komodo

- `grafana-lgtm` provides local Loki/Grafana/Tempo/Mimir style observability.
- `cadvisor` and `docker-socket-proxy` expose container metrics safely.
- `dozzle.ravil.space` provides Docker log viewing (Dozzle can't mix Kubernetes and Docker modes; there is no Kubernetes log viewer).
- Traefik access logs are the authoritative check for routed HTTP/TLS behavior; use them when verifying public services.

## Storage, data, and backups

### Persistent data locations

- Kubernetes PVs are provisioned by Proxmox CSI where applicable.
- Docker stacks use named Docker volumes and bind mounts defined in `komodo/stacks/<name>/compose.yaml`.
- Proxmox VMs/LXCs use `raid1`, `nvme-thin`, `local-lvm`, and related storage pools.
- Fileserver and SMB storage provide shared/backup-oriented capacity.
- `komodo` (122) mounts: `mp0` `raid1:subvol-122-disk-1` → `/mnt/raid1` (Immich, Paperless; backed up),
  `mp1` bind `/mnt/pve/smb/audiobooks` → `/mnt/audiobooks` (read-only), `mp2` bind
  `/raid1/subvol-117-disk-0/torrents` → `/mnt/torrents` (torrents, on the fileserver SMB share).
  Bind mounts need root@pam: set them with `pct set` on the host, Terraform only keeps them.

### Backup posture

- `proxmox-backup-server` runs as LXC `103`.
- `pbs-s3-blackbaze` is configured as PBS storage.
- `smb` storage is available for backup/image content.
- LXC mount points are backed up only with `backup=1`: komodo `mp0` is, the fileserver's `mp0` (`/mnt/raid1`,
  including `torrents`) and the bind mounts are not.
- Critical app-level backups still depend on each stack's volume/database strategy; verify per stack before destructive changes.

## Deployment and GitOps flows

### Infrastructure flow

1. Terraform under `terraform/` manages Proxmox (Talos VMs and LXC containers), Talos, Proxmox CSI, and sealed-secrets bootstrap pieces.
   CI (`.github/workflows/terraform.yaml`) plans on PRs and applies on `main` from the self-hosted runner.
2. Talos nodes run Kubernetes on Proxmox VMs.
3. Kubernetes manifests under `k8s/` are reconciled by ArgoCD.
4. External/public routes are wired through Gateway API and the Komodo Traefik `k8s` SNI passthrough router.

### Kubernetes app flow

1. Add or change manifests under `k8s/apps/` or `k8s/infra/`.
2. For new public K8s hostnames, add the hostname to the `k8s` TCP router in `komodo/stacks/traefik/dynamic/external.yml`.
3. ArgoCD syncs the desired state.
4. Verify pods, routes and certificate state.

### Komodo app flow

1. Add or change `komodo/stacks/<name>/compose.yaml`.
2. Add/update the stack entry in `komodo/stacks.toml` (never `deploy = true`).
3. Keep secrets in Komodo variables/secrets or stack-local `.env` files on the host, not in Git.
4. On merge, `.github/workflows/komodo-deploy.yaml` runs the resource sync, destroys stacks removed from `stacks.toml` (`compose down`, volumes kept; the sync itself never deletes), then deploys changed stacks one by one.
   Traefik deploys are wrapped in the Umami privacy gate (`.github/scripts/privacy_gate_check.py`: exact `ignoreURLs[0..2]`, `[6]`, `[7]`
   for health-core and `[3..5]` for Hermes auth/WebSocket/ticket paths, in the compose and the running Traefik),
   which `.github/workflows/privacy-gate.yaml` also runs nightly against the running Traefik. `health-core` deploys run it too,
   with `--routers`: every router in its compose must be an exact `Path` the health-core exclusions cover.
5. Verify container status, app logs, HTTPS status, and Docker Traefik access logs.

### Git workflow

- Never push directly to `main`.
- Use a feature branch and pull request.
- Treat docs changes like infrastructure changes: keep them reviewable and close to the code they describe.

## Operational source of truth

Use these sources when refreshing this document:

- **UniFi/router:** UniFi API using `UNIFI_API_KEY`; start with `/ea/hosts` and `/ea/sites`.
- **Proxmox:** Proxmox API or `terraform/modules/proxmox/` and `terraform/modules/talos/`.
- **Kubernetes live:** `kubectl get nodes,pods,svc,httproutes,tlsroutes -A` and ArgoCD applications.
- **Kubernetes desired state:** `k8s/infra/` and `k8s/apps/`.
- **Edge routing:** `komodo/stacks/traefik/dynamic/external.yml`.
- **Docker desired state:** `komodo/stacks/` and `komodo/stacks.toml`.
- **Docker live state:** `ssh 192.168.1.166 'docker ps'` and Traefik logs.
- **Service verification:** always check Traefik access logs, not only `curl` HTTP status.

## Known architecture notes

- Kubernetes terminates TLS itself, so its hostnames are TLS-passthrough TCP routes in the Komodo Traefik and must be listed explicitly; everything else is an HTTP route there.
- If a hostname appears in both Kubernetes and Komodo definitions, the TCP (passthrough) route wins; confirm with the Traefik dashboard before changing it.
- IDS/IPS is currently disabled on the UniFi gateway; security is primarily service auth, TLS, segmentation by host/platform, and GitOps/IaC discipline.
