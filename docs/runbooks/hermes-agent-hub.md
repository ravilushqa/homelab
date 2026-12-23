# Runbook: connecting Hermes to Agent Hub

Hermes (LXC 114, `hermes.lan`) and the `agent-hub` Komodo stack talk in both directions over the LAN:

- the hub starts runs through the Hermes API server on `192.168.1.65:8642`;
- Hermes calls the hub as an MCP server on `komodo.lan:8093`.

LXC 114 is not managed by Terraform, so these settings are applied by hand. This file is their source of truth.

## Settings

Never put tokens or keys in this repo.

`/home/claw/.hermes/.env`:

| Variable | Value | Same secret as the Komodo variable |
| --- | --- | --- |
| `API_SERVER_KEY` | random, at least 32 characters | `AGENT_HUB_HERMES_API_KEY` |
| `API_SERVER_HOST` | `192.168.1.65` | |
| `MCP_AGENT_HUB_API_KEY` | random, at least 32 characters | `AGENT_HUB_HERMES_TOKEN` |

`/home/claw/.hermes/config.yaml`, inside `mcp_servers`:

```yaml
  agent-hub:
    url: http://komodo.lan:8093/mcp
    headers:
      Authorization: Bearer ${MCP_AGENT_HUB_API_KEY}
```

Then restart `hermes-gateway`.

## Firewall

The API server can run commands, so only the Komodo host may reach it. It must never get a Traefik route.

`/etc/systemd/system/agent-hub-fw.service` (root):

```ini
[Unit]
Description=Limit the Hermes API server (8642) to the Agent Hub host
After=nftables.service
Before=network-online.target

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/sbin/nft 'add table inet agent_hub_fw; add chain inet agent_hub_fw input { type filter hook input priority 0; policy accept; }; add rule inet agent_hub_fw input iifname != "lo" ip saddr != 192.168.1.166 tcp dport 8642 drop; add rule inet agent_hub_fw input iifname != "lo" meta nfproto ipv6 tcp dport 8642 drop'
ExecStop=/sbin/nft delete table inet agent_hub_fw

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload && systemctl enable --now agent-hub-fw
```

## Checks

- From the Komodo host: `curl -s -o /dev/null -w '%{http_code}\n' http://192.168.1.65:8642/health` returns 200.
- From any other LAN machine the same request times out.
- In Hermes, `hermes mcp test agent-hub` lists the hub tools.

## Rollback

Remove `API_SERVER_KEY`, `API_SERVER_HOST` and the `agent-hub` MCP entry, run
`systemctl disable --now agent-hub-fw`, and restart `hermes-gateway`.
