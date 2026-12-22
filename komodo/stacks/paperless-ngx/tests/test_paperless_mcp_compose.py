import re
import unittest
from pathlib import Path

import yaml


class PaperlessMCPComposeTests(unittest.TestCase):
    def setUp(self):
        compose = yaml.safe_load((Path(__file__).resolve().parents[1] / "compose.yaml").read_text())
        self.services = compose["services"]
        self.service = self.services["paperless-mcp"]
        self.labels = dict(label.split("=", 1) for label in self.service["labels"])

    def test_not_published_past_traefik(self):
        self.assertNotIn("ports", self.service)

    def test_machine_routes_accept_only_anthropic(self):
        routers = "traefik.http.routers."
        self.assertIn("paperless-mcp-anthropic@docker", self.labels[routers + "paperless-mcp.middlewares"])
        self.assertEqual(
            self.labels["traefik.http.middlewares.paperless-mcp-anthropic.ipallowlist.sourcerange"],
            "160.79.104.0/21,153.61.216.0/21",
        )

    def test_public_routes_are_only_the_browser_login(self):
        rule = self.labels["traefik.http.routers.paperless-mcp-login.rule"]
        self.assertEqual(set(re.findall(r"Path\(`([^`]+)`\)", rule)), {"/authorize", "/consent", "/auth/callback"})
        self.assertNotIn("PathPrefix", rule)
        # Every router must be one of the two checked here
        names = {key.split(".")[3] for key in self.labels if key.startswith("traefik.http.routers.")}
        self.assertEqual(names, {"paperless-mcp", "paperless-mcp-login"})

    def test_rights_are_limited(self):
        env = self.service["environment"]
        self.assertEqual(env["PAPERLESS_MCP_TOOLSETS"], "core")
        self.assertEqual(
            set(env["PAPERLESS_MCP_DISABLED_TOOLS"].split(",")), {"delete_document", "delete_note", "delete_taxonomy_item"}
        )
        self.assertNotIn("PAPERLESS_MCP_HTTP_AUTH_TOKENS", env)

    def test_acts_as_its_own_user_not_the_admin(self):
        self.assertNotIn("PAPERLESS_API_TOKEN", str(self.service))
        self.assertNotIn("PAPERLESS_TOKEN", self.service["environment"])
        self.assertIn("mcp-token:/run/paperless-mcp:ro", self.service["volumes"])

    def test_access_sidecar_runs_the_webserver_version(self):
        self.assertEqual(self.services["paperless-mcp-access"]["image"], self.services["webserver"]["image"])

    def test_image_is_pinned_by_digest(self):
        self.assertRegex(self.service["image"], r":\d+\.\d+\.\d+@sha256:[0-9a-f]{64}$")


if __name__ == "__main__":
    unittest.main()
