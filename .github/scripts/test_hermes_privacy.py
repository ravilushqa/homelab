"""
Hermes privacy stage 1: Umami ignoreURLs[3..5] for Hermes auth, WebSocket and ticket paths.

The exclusions land in the global `umami` middleware BEFORE any Hermes route is
published. Stage 1 (PR #958) shipped the labels; stage 2 adds the route and makes
privacy_gate_check.py require [3..5] in source and live Traefik. Path-based exclusions
apply on every hostname.
All credentials below are synthetic markers, never real values.

  [3] auth:    /login, /auth namespace, /api/auth namespace
  [4] ws:      exact static WebSocket endpoints (core sockets accept ?ticket=/?token=)
  [5] tickets: socket/file ticket helpers + redeem paths, /api/relay/ and
               /api/plugins/ proxy namespaces (REST shares these namespaces, so
               plugin and relayed REST is excluded too)
"""

import re
import sys
import unittest
from pathlib import Path

_HERE = Path(__file__).parent
_REPO_ROOT = _HERE.parent.parent
_COMPOSE = _REPO_ROOT / "komodo/stacks/traefik/compose.yaml"
_STACKS_DIR = _REPO_ROOT / "komodo/stacks"
_STACKS_TOML = _REPO_ROOT / "komodo/stacks.toml"
_EXTERNAL_YML = _REPO_ROOT / "komodo/stacks/traefik/dynamic/external.yml"

sys.path.insert(0, str(_HERE))
from privacy_gate_check import (  # noqa: E402
    _REQUIRED_IGNORE_URLS,
    _normalize_compose_value,
    _parse_traefik_service_block,
    check_source,
)

_PREFIX = "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs"

# Patterns after Compose `$$` -> `$` normalization (what Go regexp sees).
EXPECTED = {
    3: r"^/(login|(api/)?auth(/[^?]*)?)(\?.*)?$",
    4: r"^/api/(ws|pty|console|pub|events|host-terminal|display/ws|audio/(transcribe|speak)-stream)(\?.*)?$",
    5: r"^/api/(webapp/socket-ticket|files/(ticket|download|stream)|fs/download|(relay|plugins)/[^?]*)(\?.*)?$",
}

# Synthetic markers only.
T = "SYNTHETIC-TICKET-MARKER"
K = "SYNTHETIC-TOKEN-MARKER"

POSITIVE = {
    3: [
        "/login", "/login?next=%2Fchat",
        "/auth/login", "/auth/login?provider=pocketid",
        f"/auth/callback?code={K}&state={T}", f"/auth/callback?state={T}&code={K}",
        "/auth/native/authorize?client=android", "/auth/native/token", "/auth/native/refresh",
        "/auth/password-login", "/auth/logout", "/auth",
        "/api/auth/me", "/api/auth/providers", f"/api/auth/ws-ticket?x={T}", "/api/auth",
    ],
    4: [
        "/api/ws", f"/api/ws?ticket={T}", f"/api/ws?profile=p&ticket={T}",
        f"/api/ws?ticket={T}&profile=p", f"/api/pty?token={K}&resume=r", "/api/console",
        "/api/pub", f"/api/events?channel=c&token={K}", "/api/host-terminal",
        "/api/display/ws", f"/api/audio/transcribe-stream?ticket={T}", "/api/audio/speak-stream",
    ],
    5: [
        "/api/webapp/socket-ticket", "/api/webapp/socket-ticket?socket=relay",
        "/api/files/ticket", f"/api/files/download?token={K}&path=%2Ftmp%2Fa",
        f"/api/files/download?path=%2Ftmp%2Fa&token={K}",
        f"/api/fs/download?path=a&ticket={T}", f"/api/fs/download?ticket={T}&path=a",
        f"/api/files/stream?ticket={T}&path=v.mp4",
        f"/api/relay/conn-1/api/ws?relay_ticket={T}", "/api/relay/conn-1/api/sessions",
        "/api/relay/", "/api/plugins/kanban/ws", f"/api/plugins/kanban/items?ticket={T}",
    ],
}

NEGATIVE_LOOKALIKES = [
    "/loginx", "/login/extra", "/logins", "/authx", "/author", "/authorize",
    "/api/authx", "/api/author/1", "/x/auth/login", "/api/v1/auth/login",
    "/api/wsx", "/api/ws/extra", "/api/ws2", "/api/ptyx", "/api/consoles",
    "/api/events/list", "/api/eventsx", "/api/public", "/api/host-terminals",
    "/api/display/wsx", "/api/display", "/api/audio/transcribe", "/api/audio/speak-streams",
    "/api/webapp/socket-tickets", "/api/webapp/socket-ticket/x", "/api/files/tickets",
    "/api/files/read", "/api/files/read?path=a", "/api/files/downloads", "/api/files/stream/x",
    "/api/fs/rename", "/api/fs/download/x", "/api/relay", "/api/relayx/a", "/api/plugins",
    "/api/pluginsx/a", "/prefix/api/ws", "//api/ws", "api/ws",
]

ORDINARY = [
    "/", "/?utm_source=x", "/chat", "/sessions/abc", "/settings", "/favicon.ico",
    "/assets/app.js", "/api/sessions", "/api/status", "/api/config?x=1", "/api/models",
    "/api", "/ingest/other", "/nutritionx", "/nutrition",  # /nutrition/... is health-core's (ignoreURLs[7])
]

# Constructs Python accepts but Go regexp (RE2) rejects.
_NON_RE2 = re.compile(r"\(\?[=!<]|\(\?P=|\\[1-9]|[*+?}]\+|\(\?>|\\[AZz]")


def _labels():
    block = _parse_traefik_service_block(_COMPOSE.read_text(encoding="utf-8"))
    assert "parse_error" not in block, block.get("parse_error")
    return block


def _ignore_labels():
    out = {}
    for raw in _labels()["labels"]:
        key, sep, value = raw.partition("=")
        m = re.fullmatch(re.escape(_PREFIX) + r"\[(\d+)\]", key.strip())
        if sep and m:
            idx = int(m.group(1))
            assert idx not in out, f"duplicate ignoreURLs[{idx}]"
            out[idx] = value
    return out


class TestHermesIgnoreLabels(unittest.TestCase):
    def test_exact_label_set(self):
        # 0..2, 6 and 7: health-core (privacy_gate_check.py); 3..5: Hermes.
        self.assertEqual(sorted(_ignore_labels()), [0, 1, 2, 3, 4, 5, 6, 7])

    def test_new_patterns_exact(self):
        labels = _ignore_labels()
        for idx, expected in EXPECTED.items():
            with self.subTest(idx=idx):
                self.assertIn(idx, labels)
                self.assertEqual(_normalize_compose_value(labels[idx]), expected)

    def test_existing_health_labels_unchanged(self):
        labels = _ignore_labels()
        for suffix, expected, _, _ in _REQUIRED_IGNORE_URLS:
            idx = int(re.fullmatch(r"ignoreURLs\[(\d+)\]", suffix).group(1))
            if idx in EXPECTED:  # Hermes' own, checked in test_new_patterns_exact
                continue
            self.assertEqual(_normalize_compose_value(labels[idx]), expected)

    def test_compose_source_escaping(self):
        # YAML source must carry `\\?` (YAML -> `\?`) and `$$` (Compose -> `$`).
        text = _COMPOSE.read_text(encoding="utf-8")
        for idx in EXPECTED:
            line = next((l for l in text.splitlines()
                         if f"ignoreURLs[{idx}]=" in l and not l.strip().startswith("#")), None)
            with self.subTest(idx=idx):
                self.assertIsNotNone(line, f"ignoreURLs[{idx}] missing")
                self.assertTrue(line.rstrip().endswith('(\\\\?.*)?$$"'), line)
                self.assertNotRegex(line.replace("$$", ""), r"\$")

    def test_no_duplicate_label_keys(self):
        keys = [raw.partition("=")[0].strip() for raw in _labels()["labels"]]
        self.assertEqual(len(keys), len(set(keys)))


class TestHermesPatternBehaviour(unittest.TestCase):
    def test_re2_compatible_and_anchored(self):
        for idx, pat in EXPECTED.items():
            with self.subTest(idx=idx):
                self.assertTrue(pat.startswith("^/") and pat.endswith("(\\?.*)?$"))
                self.assertIsNone(_NON_RE2.search(pat))
                self.assertNotIn("(?", pat)  # capturing groups only
                self.assertNotIn(",", pat)   # Traefik label slice splitting
                re.compile(pat)

    def test_positive(self):
        for idx, urls in POSITIVE.items():
            pat = re.compile(EXPECTED[idx])
            for url in urls:
                with self.subTest(idx=idx, url=url):
                    self.assertTrue(pat.search(url))

    def _excluded(self, url):
        pats = [p for _, p, _, _ in _REQUIRED_IGNORE_URLS] + list(EXPECTED.values())
        return any(re.search(p, url) for p in pats)  # Go MatchString is unanchored search

    def test_lookalikes_not_excluded(self):
        for url in NEGATIVE_LOOKALIKES:
            with self.subTest(url=url):
                self.assertFalse(self._excluded(url))

    def test_ordinary_pages_and_unrelated_apis_tracked(self):
        for url in ORDINARY:
            with self.subTest(url=url):
                self.assertFalse(self._excluded(url))

    def test_nothing_excludes_everything(self):
        for pat in EXPECTED.values():
            self.assertIsNone(re.search(pat, "/"))
            self.assertIsNone(re.search(pat, "/api/"))


class TestStage1Scope(unittest.TestCase):
    def test_existing_source_gate_still_passes(self):
        ok, messages = check_source(str(_COMPOSE))
        self.assertTrue(ok, "\n".join(messages))

    def test_middleware_order_unchanged(self):
        self.assertIn("--entrypoints.websecure.http.middlewares=crowdsec@docker,umami@docker",
                      _labels()["command"])

    def test_no_hermes_stack_or_docker_route(self):
        # Hermes runs outside Docker: no Komodo stack and no Docker-label router may publish it.
        # (Prose mentions such as honcho's description are not routes.)
        self.assertNotRegex(_STACKS_TOML.read_text(encoding="utf-8"),
                            r'(?im)^\s*name\s*=\s*"[^"]*hermes')
        self.assertFalse(any(_STACKS_DIR.glob("hermes*")))
        rule = re.compile(r"(?i)(rule|HostSNI|url)\W.*hermes|hermes.*\.ravil\.space")
        for path in _STACKS_DIR.glob("*/compose.y*ml"):
            for line in path.read_text(encoding="utf-8").splitlines():
                if line.strip().startswith("#"):
                    continue
                with self.subTest(path=path.name):
                    self.assertIsNone(rule.search(line), line)


class TestStage2RouteRequiresExclusions(unittest.TestCase):
    """Stage 2: the Hermes route may exist only while the gate requires [3..5]."""

    def _hermes_routers(self):
        import yaml
        http = (yaml.safe_load(_EXTERNAL_YML.read_text(encoding="utf-8")) or {}).get("http") or {}
        return {n: r for n, r in (http.get("routers") or {}).items()
                if "hermes" in n.lower() or "hermes" in str(r.get("rule", "")).lower()}

    def test_hermes_route_is_the_single_reviewed_router(self):
        self.assertEqual(sorted(self._hermes_routers()), ["hermes"])

    def test_gate_requires_all_three_hermes_exclusions(self):
        if not self._hermes_routers():
            self.skipTest("no Hermes route")
        required = {s: p for s, p, _, _ in _REQUIRED_IGNORE_URLS}
        for idx, expected in EXPECTED.items():
            with self.subTest(idx=idx):
                self.assertEqual(required.get(f"ignoreURLs[{idx}]"), expected)

    def test_gate_samples_agree_with_stage1_contract(self):
        by_suffix = {s: (pos, neg) for s, _, pos, neg in _REQUIRED_IGNORE_URLS}
        for idx in EXPECTED:
            pos, neg = by_suffix[f"ignoreURLs[{idx}]"]
            with self.subTest(idx=idx):
                self.assertTrue(set(pos) <= set(POSITIVE[idx]), pos)
                self.assertTrue(set(neg) <= set(NEGATIVE_LOOKALIKES + ORDINARY), neg)

    def test_source_gate_rejects_compose_without_hermes_exclusions(self):
        import tempfile, os
        text = "\n".join(l for l in _COMPOSE.read_text(encoding="utf-8").splitlines()
                         if not any(f"ignoreURLs[{i}]=" in l for i in EXPECTED))
        with tempfile.NamedTemporaryFile("w", suffix=".yaml", delete=False) as f:
            f.write(text)
        try:
            ok, _ = check_source(f.name)
        finally:
            os.unlink(f.name)
        self.assertFalse(ok)


if __name__ == "__main__":
    unittest.main()
