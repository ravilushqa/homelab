"""Contracts for the external Hermes route and existing external routes."""

import unittest
from pathlib import Path

import yaml


EXTERNAL = Path(__file__).resolve().parents[2] / "komodo/stacks/traefik/dynamic/external.yml"


class ExternalRoutesTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with EXTERNAL.open() as stream:
            cls.config = yaml.safe_load(stream)

    def test_hermes_is_lan_only_without_password_login(self):
        http = self.config["http"]
        # Hermes does OIDC with PocketID itself; oidc-auth in front would break the Android
        # client. Dropping ClientIP publishes Hermes to the internet: that needs explicit
        # approval (docs/runbooks/hermes-mobile-https.md), not just an edit to this test.
        self.assertEqual(http["routers"]["hermes"], {
            "rule": "Host(`hermes.ravil.space`)"
                    " && ClientIP(`192.168.1.0/24`) && !ClientIP(`192.168.1.1`)"
                    " && !PathRegexp(`(?i)password-login`)",
            "entryPoints": ["websecure"],
            "tls": {"certResolver": "cloudflare"},
            "service": "hermes",
        })
        self.assertEqual(http["services"]["hermes"], {
            "loadBalancer": {"servers": [{"url": "http://192.168.1.65:9119"}]},
        })

    def test_existing_routes_are_preserved(self):
        http = self.config["http"]
        for name, host, url, middlewares, transport in (
            ("ha", "ha.ravil.space", "http://192.168.1.153:8123", None, None),
            ("proxmox", "proxmox.ravil.space", "https://192.168.1.100:8006", ["oidc-auth@docker"], "proxmox"),
            ("pbs", "pbs.ravil.space", "https://192.168.1.121:8007", ["oidc-auth@docker"], "proxmox"),
        ):
            with self.subTest(route=name):
                router = {"rule": f"Host(`{host}`)", "entryPoints": ["websecure"],
                          "tls": {"certResolver": "cloudflare"}, "service": name}
                if middlewares:
                    router["middlewares"] = middlewares
                balancer = {"servers": [{"url": url}]}
                if transport:
                    balancer["serversTransport"] = transport
                self.assertEqual(http["routers"][name], router)
                self.assertEqual(http["services"][name], {"loadBalancer": balancer})
        self.assertEqual(self.config["tcp"], {
            "routers": {"k8s": {"entryPoints": ["websecure"],
                                "rule": "HostSNI(`argocd.ravil.space`)",
                                "tls": {"passthrough": True}, "service": "k8s"}},
            "services": {"k8s": {"loadBalancer": {"servers": [{"address": "192.168.1.222:443"}]}}},
        })


if __name__ == "__main__":
    unittest.main()
