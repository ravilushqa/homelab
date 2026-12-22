"""
Privacy gate and compose validation tests.

Tests:
  - Source check: correct labels pass; comment-only / wrong-service / missing fail.
  - Exact regex validation with positive/negative URL samples.
  - Live SSH check with fixtures: ok / missing-nutrition / stale-live / log-drop-missing.
  - Malformed patterns fail (substring-only, wrong regex shape).
  - Gate CLI integration tests using isolated fixtures.
  - Deployment ordering in komodo-deploy.yaml.
  - Router check for Docker stacks serving health-connect paths (health-core).
"""

import os
import re
import stat
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

_HERE = Path(__file__).parent
_REPO_ROOT = _HERE.parent.parent
_GATE_SCRIPT = _HERE / "privacy_gate_check.py"
_FIXTURES_DIR = _HERE / "fixtures/privacy_gate"

# Import gate functions for unit tests
sys.path.insert(0, str(_HERE))
from privacy_gate_check import (
    check_source,
    check_live,
    _parse_traefik_service_block,
    _normalize_compose_value,
    _validate_ignore_pattern,
    _REQUIRED_IGNORE_URLS,
    _NoDupKeyLoader,
    check_routers,
    _path_is_excluded,
)
import yaml as _yaml


class TestComposeNormalization(unittest.TestCase):
    def test_double_dollar_normalized(self):
        self.assertEqual(_normalize_compose_value("^/path(\\?.*)?$$"), "^/path(\\?.*)?$")

    def test_single_dollar_unchanged(self):
        self.assertEqual(_normalize_compose_value("no_dollar"), "no_dollar")

    def test_no_backslash_doubling(self):
        # PyYAML already unescapes \\? → \? before we receive it;
        # _normalize_compose_value must not double-unescape.
        self.assertEqual(_normalize_compose_value("\\?"), "\\?")


class TestYAMLDuplicateKeyRejection(unittest.TestCase):
    def test_duplicate_key_raises(self):
        yaml_text = "key: value1\nkey: value2\n"
        with self.assertRaises(_yaml.YAMLError):
            _yaml.load(yaml_text, Loader=_NoDupKeyLoader)

    def test_invalid_yaml_returns_parse_error(self):
        block = _parse_traefik_service_block("services:\n  traefik:\n    labels:\n      - [unclosed")
        self.assertIn("parse_error", block)

    def test_valid_yaml_no_error(self):
        yaml_text = "services:\n  traefik:\n    labels:\n      - key=value\n"
        block = _parse_traefik_service_block(yaml_text)
        self.assertNotIn("parse_error", block)


class TestYAMLServiceParsing(unittest.TestCase):
    """Verify label extraction is scoped to traefik service only."""

    def test_extracts_traefik_labels_only(self):
        # Raw string: \\\\ in the YAML source → \\ parsed by PyYAML → \? in value
        yaml = r"""
services:
  traefik:
    image: traefik:latest
    labels:
      - "traefik.enable=true"
      - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[0]=^/ingest/health-connect(\\?.*)?$$"
  whoami:
    labels:
      - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[0]=^/other-path$$"
"""
        block = _parse_traefik_service_block(yaml)
        vals = [l for l in block["labels"] if "ignoreURLs[0]" in l]
        self.assertEqual(len(vals), 1)
        self.assertIn("/ingest/health-connect", vals[0])
        # Must NOT include the whoami label
        for l in block["labels"]:
            self.assertNotIn("/other-path", l)

    def test_missing_traefik_service_returns_empty(self):
        yaml = """
services:
  whoami:
    labels:
      - "something=value"
"""
        block = _parse_traefik_service_block(yaml)
        self.assertEqual(block["labels"], [])

    def test_extracts_command_args(self):
        yaml = """
services:
  traefik:
    command:
      - --accesslog=true
      - --accesslog.fields.queryparameters.defaultmode=drop
      - --accesslog.fields.headers.defaultmode=drop
    labels:
      - "traefik.enable=true"
"""
        block = _parse_traefik_service_block(yaml)
        self.assertTrue(any("queryparameters.defaultmode=drop" in a for a in block["command"]))
        self.assertTrue(any("headers.defaultmode=drop" in a for a in block["command"]))


class TestPatternValidation(unittest.TestCase):
    def test_correct_pattern_passes(self):
        suffix, expected, pos, neg = _REQUIRED_IGNORE_URLS[1]
        ok, msg = _validate_ignore_pattern(expected, suffix, expected, pos, neg)
        self.assertTrue(ok, msg)

    def test_substring_only_pattern_fails(self):
        suffix, expected, pos, neg = _REQUIRED_IGNORE_URLS[1]
        # "/nutrition/queue" without anchors matches more broadly → different from expected
        ok, msg = _validate_ignore_pattern("/nutrition/queue", suffix, expected, pos, neg)
        self.assertFalse(ok, "Substring-only pattern must fail — not equal to expected")

    def test_malformed_regex_fails(self):
        suffix, expected, pos, neg = _REQUIRED_IGNORE_URLS[1]
        ok, msg = _validate_ignore_pattern("[invalid(regex", suffix, expected, pos, neg)
        self.assertFalse(ok)

    def test_positive_sample_must_match(self):
        # Pattern that doesn't match the query-string variant
        suffix, expected, pos, neg = _REQUIRED_IGNORE_URLS[1]
        bad = r"^/nutrition/queue$"  # no query string support
        ok, msg = _validate_ignore_pattern(bad, suffix, expected, pos, neg)
        self.assertFalse(ok, "Pattern missing query-string support must fail positive test")

    def test_negative_sample_must_not_match(self):
        suffix, expected, pos, neg = _REQUIRED_IGNORE_URLS[1]
        # A too-broad pattern that matches negative samples
        bad = r"^/nutrition/.*$"
        ok, msg = _validate_ignore_pattern(bad, suffix, expected, pos, neg)
        self.assertFalse(ok, "Too-broad pattern must fail negative test")


class TestSourceCheck(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.compose_path = _REPO_ROOT / "komodo/stacks/traefik/compose.yaml"

    def test_actual_compose_passes(self):
        passed, msgs = check_source(str(self.compose_path))
        self.assertTrue(passed, "Actual traefik compose must pass:\n" + "\n".join(msgs))

    def test_missing_nutrition_queue_label_fails(self):
        text = self.compose_path.read_text()
        lines = text.splitlines()
        filtered = [l for l in lines if not ("ignoreURLs[1]" in l and "nutrition/queue" in l)]
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write("\n".join(filtered))
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed)
        finally:
            os.unlink(fpath)

    def test_comment_only_label_fails(self):
        """Path in comment only is not a label — must fail."""
        text = self.compose_path.read_text()
        lines = text.splitlines()
        new_lines = []
        for line in lines:
            if "ignoreURLs[1]" in line and "nutrition/queue" in line and not line.strip().startswith("#"):
                new_lines.append("      # (disabled) " + line.strip())
            elif "ignoreURLs[2]" in line and "nutrition/ack" in line and not line.strip().startswith("#"):
                new_lines.append("      # (disabled) " + line.strip())
            else:
                new_lines.append(line)
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write("\n".join(new_lines))
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "Comment-only labels must fail source check")
        finally:
            os.unlink(fpath)

    def test_missing_accesslog_drop_fails(self):
        text = self.compose_path.read_text()
        modified = text.replace(
            "--accesslog.fields.queryparameters.defaultmode=drop",
            "--accesslog.fields.queryparameters.defaultmode=keep"
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed)
        finally:
            os.unlink(fpath)

    def test_wrong_service_label_not_counted(self):
        """Labels on a different service must not satisfy the gate."""
        yaml = """
services:
  traefik:
    command:
      - --accesslog.fields.queryparameters.defaultmode=drop
      - --accesslog.fields.headers.defaultmode=drop
    labels:
      - "traefik.enable=true"
  whoami:
    labels:
      - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[0]=^/ingest/health-connect(\\?.*)?$$"
      - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[1]=^/nutrition/queue(\\?.*)?$$"
      - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[2]=^/nutrition/ack(\\?.*)?$$"
"""
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(yaml)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "Labels on wrong service must not count")
        finally:
            os.unlink(fpath)

    def test_conflicting_defaultmode_keep_fails(self):
        """A conflicting --defaultmode=keep after =drop must fail source check."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        # Insert the conflicting arg inside the traefik command block (after the headers drop line)
        # so it is parsed as a traefik.command entry, not as an unrelated YAML section.
        modified = text.replace(
            "      - --accesslog.fields.headers.defaultmode=drop",
            "      - --accesslog.fields.headers.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.defaultmode=keep",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "Conflicting defaultmode=keep must fail source check")
        finally:
            os.unlink(fpath)

    def test_per_field_header_keep_in_command_fails(self):
        """Per-field headers.names.*=keep in traefik command must fail source check."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.headers.defaultmode=drop",
            "      - --accesslog.fields.headers.defaultmode=drop\n"
            "      - --accesslog.fields.headers.names.X-Nutrition-Token=keep",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed,
                "Per-field header keep override must fail source check")
        finally:
            os.unlink(fpath)

    def test_per_field_qp_redact_in_command_fails(self):
        """Per-field queryparameters.names.*=redact in traefik command must fail."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
            "      - --accesslog.fields.queryparameters.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.names.token=redact",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed,
                "Per-field queryparameter redact override must fail source check")
        finally:
            os.unlink(fpath)

    def test_conflicting_defaultmode_redact_fails(self):
        """--accesslog.fields.*.defaultmode=redact must fail source check (same as keep)."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
            "      - --accesslog.fields.queryparameters.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.defaultmode=redact",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed,
                "Conflicting defaultmode=redact must fail source check")
        finally:
            os.unlink(fpath)

    def test_duplicate_defaultmode_drop_fails(self):
        """Duplicate --accesslog.fields.*.defaultmode=drop must fail source check."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
            "      - --accesslog.fields.queryparameters.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed,
                "Duplicate defaultmode=drop must fail source check (ambiguous)")
        finally:
            os.unlink(fpath)

    def test_per_field_unknown_mode_fails(self):
        """Per-field setting with unknown mode (not =drop) must fail source check."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
            "      - --accesslog.fields.queryparameters.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.names.token=unknown",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed,
                "Per-field unknown mode must fail source check")
        finally:
            os.unlink(fpath)

    def test_per_field_drop_allowed(self):
        """Per-field =drop override must NOT fail source check (it reinforces defaultmode)."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
            "      - --accesslog.fields.queryparameters.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.names.token=drop",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertTrue(passed,
                "Per-field =drop override must be allowed:\n" + "\n".join(msgs))
        finally:
            os.unlink(fpath)

    def test_invalid_yaml_fails(self):
        """Malformed YAML (invalid syntax) must fail source check."""
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write("services:\n  traefik:\n    labels:\n      - [unclosed\n")
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "Invalid YAML must fail")
        finally:
            os.unlink(fpath)

    def test_duplicate_yaml_key_fails(self):
        """Duplicate key in YAML must fail source check."""
        yaml = """
services:
  traefik:
    command:
      - --accesslog.fields.queryparameters.defaultmode=drop
      - --accesslog.fields.headers.defaultmode=drop
    labels:
      - "traefik.enable=true"
services:
  whoami:
    image: traefik/whoami
"""
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(yaml)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "Duplicate YAML key must fail")
        finally:
            os.unlink(fpath)


class TestLiveSSHFixtures(unittest.TestCase):
    def test_ok_fixture_passes(self):
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_ok.txt"),
        )
        self.assertTrue(passed, "\n".join(msgs))

    def test_missing_nutrition_fixture_fails(self):
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_missing_nutrition.txt"),
        )
        self.assertFalse(passed, "Missing nutrition patterns must fail")

    def test_stale_live_fails(self):
        """Stale running container (no nutrition exclusions) must fail."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_stale_live.txt"),
        )
        self.assertFalse(passed)

    def test_missing_log_drops_fails(self):
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_missing_log_drops.txt"),
        )
        self.assertFalse(passed, "Missing log drop flags must fail")

    def test_malformed_pattern_fails(self):
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_malformed_pattern.txt"),
        )
        self.assertFalse(passed, "Malformed/wrong pattern must fail")

    def test_empty_fixture_fails_closed(self):
        with tempfile.NamedTemporaryFile(mode='w', suffix='.txt', delete=False) as f:
            f.write("")
            fpath = f.name
        try:
            passed, msgs = check_live(host="(fixture)", fixture_path=fpath)
            self.assertFalse(passed)
        finally:
            os.unlink(fpath)

    def test_no_fixture_no_host_fails_closed(self):
        """No fixture and unreachable host → fail closed."""
        passed, msgs = check_live(host="192.0.2.1")  # TEST-NET, unreachable
        self.assertFalse(passed)

    def test_stopped_container_fails(self):
        """Stopped container (running=false) must fail even with correct labels."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_stopped.txt"),
        )
        self.assertFalse(passed, "Stopped container must fail live gate")
        self.assertTrue(any("not running" in m or "running=false" in m or "CLOSED" in m
                            for m in msgs), f"Expected running failure message, got: {msgs}")

    def test_field_override_fails(self):
        """Per-field accesslog override (qp_override=true) must fail."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_with_overrides.txt"),
        )
        self.assertFalse(passed, "Override flag must fail live gate")

    def test_missing_override_keys_fails_closed(self):
        """SSH output missing qp_override/hd_override keys must fail closed."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_missing_override_keys.txt"),
        )
        self.assertFalse(passed,
            "Missing override evidence must fail closed (cannot confirm absence)")
        # Must explicitly indicate it is failing closed, not a false ok
        self.assertTrue(any("CLOSED" in m or "missing" in m.lower() for m in msgs),
            f"Expected fail-closed message, got: {msgs}")

    def test_conflict_mode_fails(self):
        """SSH output with qp_conflict=true must fail live gate."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_conflict_mode.txt"),
        )
        self.assertFalse(passed, "Conflicting defaultmode must fail live gate")
        self.assertTrue(any("conflict" in m.lower() for m in msgs),
            f"Expected conflict message, got: {msgs}")

    def test_dup_drop_fails(self):
        """SSH output with qp_dup_drop=true must fail live gate."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_dup_drop.txt"),
        )
        self.assertFalse(passed, "Duplicate drop flag must fail live gate")

    def test_duplicate_ssh_keys_fail_closed(self):
        """SSH output with duplicate keys must fail closed (injection/extraction bug)."""
        passed, msgs = check_live(
            host="(fixture)",
            fixture_path=str(_FIXTURES_DIR / "ssh_duplicate_keys.txt"),
        )
        self.assertFalse(passed, "Duplicate SSH keys must fail closed")
        self.assertTrue(any("duplicate" in m.lower() or "CLOSED" in m for m in msgs),
            f"Expected fail-closed duplicate message, got: {msgs}")


class TestGateCLI(unittest.TestCase):
    """Run gate script as subprocess."""

    def _run_gate(self, args: list) -> subprocess.CompletedProcess:
        return subprocess.run(
            [sys.executable, str(_GATE_SCRIPT)] + args,
            capture_output=True, text=True, timeout=30,
        )

    def test_gate_passes_with_ok_fixture(self):
        result = self._run_gate([
            "--source", str(_REPO_ROOT / "komodo/stacks/traefik/compose.yaml"),
            "--ssh-fixture", str(_FIXTURES_DIR / "ssh_ok.txt"),
        ])
        self.assertEqual(result.returncode, 0,
                         result.stdout + result.stderr)

    def test_gate_fails_with_stale_live(self):
        result = self._run_gate([
            "--source", str(_REPO_ROOT / "komodo/stacks/traefik/compose.yaml"),
            "--ssh-fixture", str(_FIXTURES_DIR / "ssh_stale_live.txt"),
        ])
        self.assertNotEqual(result.returncode, 0)

    def test_gate_fails_without_live_check(self):
        result = self._run_gate([
            "--source", str(_REPO_ROOT / "komodo/stacks/traefik/compose.yaml"),
        ])
        self.assertNotEqual(result.returncode, 0)

    def test_gate_source_comment_only_rejected(self):
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        lines = text.splitlines()
        new_lines = []
        for line in lines:
            if "ignoreURLs[1]" in line and "nutrition/queue" in line and not line.strip().startswith("#"):
                new_lines.append("      # disabled: " + line.strip())
            else:
                new_lines.append(line)
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write("\n".join(new_lines))
            fpath = f.name
        try:
            result = self._run_gate([
                "--source", fpath,
                "--ssh-fixture", str(_FIXTURES_DIR / "ssh_ok.txt"),
            ])
            self.assertNotEqual(result.returncode, 0)
        finally:
            os.unlink(fpath)

    def test_live_gate_must_fail_today(self):
        """
        Production live gate MUST fail today because nutrition exclusions
        are not yet deployed to the running Traefik instance.
        The stale_live fixture represents the known current production state:
        ingest exclusion exists but nutrition exclusions are empty.
        """
        result = self._run_gate([
            "--source", str(_REPO_ROOT / "komodo/stacks/traefik/compose.yaml"),
            "--ssh-fixture", str(_FIXTURES_DIR / "ssh_stale_live.txt"),
        ])
        self.assertNotEqual(result.returncode, 0,
                             "Live gate must fail today (nutrition not deployed)")


class TestDeployWorkflow(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.wf = (_REPO_ROOT / ".github/workflows/komodo-deploy.yaml").read_text()

    def test_traefik_gates_before_hcb(self):
        gate_pos = self.wf.find('deploy_and_wait "traefik"')
        loop_pos = self.wf.find('[ "$STACK" = "traefik" ] && continue')
        self.assertGreater(gate_pos, -1)
        self.assertLess(gate_pos, loop_pos)

    def test_gate_wraps_traefik_deploy(self):
        # health-connect routes live in the traefik stack: gate before and after its deploy
        before = self.wf.find('gate_privacy_check || exit 1')
        deploy = self.wf.find('deploy_and_wait "traefik"')
        after = self.wf.find('gate_privacy_check || exit 1', deploy)
        self.assertTrue(-1 < before < deploy < after)

    def test_gate_script_invoked(self):
        self.assertIn("privacy_gate_check.py", self.wf)

    def test_live_host_in_gate(self):
        self.assertIn("--live-host", self.wf)

    def test_live_check_runs_locally(self):
        # The runner shares the Docker host with Traefik and has no SSH key
        self.assertIn("--live-host local", self.wf)

    def test_local_extract_skips_ssh(self):
        import importlib.util
        from unittest import mock
        spec = importlib.util.spec_from_file_location("privacy_gate_check", _GATE_SCRIPT)
        gate = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(gate)
        with mock.patch.object(gate.subprocess, "run") as run:
            run.return_value = mock.Mock(returncode=0, stdout="running=true\n")
            ok, lines = gate._run_ssh_extract("claw", "local")
        self.assertTrue(ok)
        self.assertEqual(run.call_args.args[0], ["bash", "-s"])



class TestSourceDefaultmodeUnknown(unittest.TestCase):
    """
    Regression: source check must reject --accesslog.fields.*.defaultmode=unknown
    (and any non-drop value) not just keep/redact.
    """

    def _compose_with_extra_cmd(self, extra_cmd: str) -> str:
        """Insert extra_cmd into the traefik command block of the actual compose."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        return text.replace(
            "      - --accesslog.fields.headers.defaultmode=drop",
            "      - --accesslog.fields.headers.defaultmode=drop\n"
            f"      {extra_cmd}",
        )

    def test_defaultmode_unknown_fails(self):
        """--accesslog.fields.headers.defaultmode=unknown must fail source check."""
        modified = self._compose_with_extra_cmd(
            "- --accesslog.fields.headers.defaultmode=unknown"
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "defaultmode=unknown must fail source check")
        finally:
            os.unlink(fpath)

    def test_defaultmode_unknown_qp_fails(self):
        """--accesslog.fields.queryparameters.defaultmode=unknown must fail source check."""
        text = (_REPO_ROOT / "komodo/stacks/traefik/compose.yaml").read_text()
        modified = text.replace(
            "      - --accesslog.fields.queryparameters.defaultmode=drop",
            "      - --accesslog.fields.queryparameters.defaultmode=drop\n"
            "      - --accesslog.fields.queryparameters.defaultmode=unknown",
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.yaml', delete=False) as f:
            f.write(modified)
            fpath = f.name
        try:
            passed, msgs = check_source(fpath)
            self.assertFalse(passed, "defaultmode=unknown on qp must fail source check")
        finally:
            os.unlink(fpath)

    def test_defaultmode_drop_only_passes(self):
        """Actual compose with only =drop must pass (sanity check for this class)."""
        passed, msgs = check_source(
            str(_REPO_ROOT / "komodo/stacks/traefik/compose.yaml")
        )
        self.assertTrue(passed, "Actual compose must still pass: " + "\n".join(msgs))


class TestFakeDockerSSH(unittest.TestCase):
    """
    Regression: run the actual SSH extraction shell script with a fake 'docker'
    binary to verify correct handling of malformed JSON, failed inspects,
    conflicting modes, and duplicate drop flags.

    These tests exercise the exception fallback paths (formerly print('false'),
    now print('error')) and the extraction logic for conflict detection.
    """

    def _run_script_with_fake_docker(
        self, fake_docker_script: str, env_extra: dict = None
    ) -> tuple:
        """
        Run _SSH_EXTRACT_SCRIPT with a fake docker command in PATH.
        Returns (returncode, lines).
        """
        from privacy_gate_check import _SSH_EXTRACT_SCRIPT
        import shutil

        tmpdir = tempfile.mkdtemp(prefix="test_fakedk_")
        try:
            # Write fake docker binary
            fake_docker = os.path.join(tmpdir, "docker")
            with open(fake_docker, "w") as f:
                f.write("#!/bin/bash\n" + fake_docker_script + "\n")
            os.chmod(fake_docker, 0o700)

            env = dict(os.environ)
            env["PATH"] = tmpdir + ":" + env.get("PATH", "")
            if env_extra:
                env.update(env_extra)

            result = subprocess.run(
                ["bash", "-s"],
                input=_SSH_EXTRACT_SCRIPT,
                capture_output=True,
                text=True,
                timeout=15,
                env=env,
            )
            lines = result.stdout.splitlines()
            return result.returncode, lines
        finally:
            import shutil as _shutil
            _shutil.rmtree(tmpdir, ignore_errors=True)

    def _parse_output(self, lines: list) -> dict:
        from privacy_gate_check import _parse_ssh_output
        result, _ = _parse_ssh_output(lines)
        return result

    def test_malformed_json_fails_closed(self):
        """docker inspect returning malformed JSON must cause extraction error (not false)."""
        fake = r"""
echo "not valid json" >&2
# Return malformed JSON for Cmd
if [[ "$*" == *"json .Config.Cmd"* ]]; then
    printf 'this is not json\n'
elif [[ "$*" == *".State.Running"* ]]; then
    printf 'true\n'
elif [[ "$*" == *".Config.Labels"* ]]; then
    printf '^/ingest/health-connect(\?.*)?$\n'
else
    printf 'true\n'
fi
"""
        rc, lines = self._run_script_with_fake_docker(fake)
        data = self._parse_output(lines)
        # Extraction errors must yield 'error' not 'false'
        # The qp_drop, hd_drop, and override/conflict/dup keys should be 'error'
        for key in ("qp_drop", "hd_drop", "qp_override", "hd_override",
                    "qp_conflict", "hd_conflict", "qp_dup_drop", "hd_dup_drop"):
            if key in data:
                self.assertNotEqual(
                    data[key], "false",
                    f"{key}='false' is unsafe evidence for malformed JSON; expected 'error'"
                )

    def test_failed_inspect_fails_closed(self):
        """docker inspect failing (exit 1) must cause extraction error."""
        fake = r"""
if [[ "$*" == *"--format"* ]]; then
    exit 1  # simulate docker inspect failure
fi
"""
        rc, lines = self._run_script_with_fake_docker(fake)
        # Script itself might fail; check that any extracted keys are 'error' not 'false'
        data = self._parse_output(lines)
        for key in ("qp_drop", "hd_drop"):
            if key in data:
                self.assertNotEqual(data[key], "false",
                    f"{key}='false' hides failed docker inspect; expected 'error'")

    def test_conflicting_unknown_mode_detected(self):
        """docker inspect returning args with defaultmode=unknown must be flagged."""
        fake = r"""
if [[ "$*" == *".State.Running"* ]]; then
    printf 'true\n'
elif [[ "$*" == *"json .Config.Cmd"* ]]; then
    printf '["--accesslog.fields.queryparameters.defaultmode=unknown"]\n'
elif [[ "$*" == *".Config.Labels"* ]]; then
    printf '^/ingest/health-connect(\?.*)?$\n'
else
    printf 'false\n'
fi
"""
        rc, lines = self._run_script_with_fake_docker(fake)
        data = self._parse_output(lines)
        # qp_conflict must be 'true' since unknown != drop
        if "qp_conflict" in data:
            self.assertEqual(data["qp_conflict"], "true",
                "defaultmode=unknown must be detected as conflicting")

    def test_conflicting_keep_mode_detected(self):
        """docker inspect returning args with defaultmode=keep must be flagged."""
        fake = r"""
if [[ "$*" == *".State.Running"* ]]; then
    printf 'true\n'
elif [[ "$*" == *"json .Config.Cmd"* ]]; then
    printf '["--accesslog.fields.headers.defaultmode=keep"]\n'
elif [[ "$*" == *".Config.Labels"* ]]; then
    printf '^/ingest/health-connect(\?.*)?$\n'
else
    printf 'false\n'
fi
"""
        rc, lines = self._run_script_with_fake_docker(fake)
        data = self._parse_output(lines)
        if "hd_conflict" in data:
            self.assertEqual(data["hd_conflict"], "true",
                "defaultmode=keep must be detected as conflicting")

    def test_conflicting_redact_mode_detected(self):
        """docker inspect returning args with defaultmode=redact must be flagged."""
        fake = r"""
if [[ "$*" == *".State.Running"* ]]; then
    printf 'true\n'
elif [[ "$*" == *"json .Config.Cmd"* ]]; then
    printf '["--accesslog.fields.queryparameters.defaultmode=redact"]\n'
elif [[ "$*" == *".Config.Labels"* ]]; then
    printf '^/ingest/health-connect(\?.*)?$\n'
else
    printf 'false\n'
fi
"""
        rc, lines = self._run_script_with_fake_docker(fake)
        data = self._parse_output(lines)
        if "qp_conflict" in data:
            self.assertEqual(data["qp_conflict"], "true",
                "defaultmode=redact must be detected as conflicting")

    def test_duplicate_drop_detected(self):
        """docker inspect returning duplicate defaultmode=drop must be flagged."""
        fake = r"""
if [[ "$*" == *".State.Running"* ]]; then
    printf 'true\n'
elif [[ "$*" == *"json .Config.Cmd"* ]]; then
    printf '["--accesslog.fields.queryparameters.defaultmode=drop","--accesslog.fields.queryparameters.defaultmode=drop"]\n'
elif [[ "$*" == *".Config.Labels"* ]]; then
    printf '^/ingest/health-connect(\?.*)?$\n'
else
    printf 'false\n'
fi
"""
        rc, lines = self._run_script_with_fake_docker(fake)
        data = self._parse_output(lines)
        if "qp_dup_drop" in data:
            self.assertEqual(data["qp_dup_drop"], "true",
                "Duplicate drop flag must be detected")

    def test_extraction_error_check_live_fails_closed(self):
        """
        check_live with SSH output containing 'error' values must fail closed.
        """
        from privacy_gate_check import check_live
        # Fixture with 'error' in override evidence keys
        fixture_lines = (
            "running=true\n"
            "ignoreURLs[0]=^/ingest/health-connect(\\?.*)?$\n"
            "ignoreURLs[1]=^/nutrition/queue(\\?.*)?$\n"
            "ignoreURLs[2]=^/nutrition/ack(\\?.*)?$\n"
            "ignoreURLs[3]=^/(login|(api/)?auth(/[^?]*)?)(\\?.*)?$\n"
            "ignoreURLs[4]=^/api/(ws|pty|console|pub|events|host-terminal|display/ws|audio/(transcribe|speak)-stream)(\\?.*)?$\n"
            "ignoreURLs[5]=^/api/(webapp/socket-ticket|files/(ticket|download|stream)|fs/download|(relay|plugins)/[^?]*)(\\?.*)?$\n"
            "qp_drop=true\n"
            "hd_drop=true\n"
            "qp_override=error\n"
            "hd_override=false\n"
            "qp_conflict=false\n"
            "hd_conflict=false\n"
            "qp_dup_drop=false\n"
            "hd_dup_drop=false\n"
        )
        with tempfile.NamedTemporaryFile(mode='w', suffix='.txt', delete=False) as f:
            f.write(fixture_lines)
            fpath = f.name
        try:
            passed, msgs = check_live(host="(fixture)", fixture_path=fpath)
            self.assertFalse(passed,
                "SSH output with extraction 'error' must fail closed")
            self.assertTrue(
                any("CLOSED" in m or "unexpected" in m.lower() or "error" in m.lower()
                    for m in msgs),
                f"Expected fail-closed message for extraction error, got: {msgs}"
            )
        finally:
            os.unlink(fpath)


class TestRouterCheck(unittest.TestCase):
    """--routers: a stack's Traefik routers may only serve exact excluded paths."""

    _HEALTH_CORE = _REPO_ROOT / "komodo/stacks/health-core/compose.yaml"

    def _check(self, rule_or_labels):
        labels = rule_or_labels if isinstance(rule_or_labels, list) else [
            f"traefik.http.routers.r.rule={rule_or_labels}",
        ]
        doc = {"services": {"app": {"image": "x", "labels": labels}}}
        with tempfile.NamedTemporaryFile(mode="w", suffix=".yaml", delete=False) as f:
            _yaml.safe_dump(doc, f)
            fpath = f.name
        try:
            return check_routers(fpath)
        finally:
            os.unlink(fpath)

    def test_health_core_compose_passes(self):
        passed, msgs = check_routers(str(self._HEALTH_CORE))
        self.assertTrue(passed, msgs)
        for router in ("health-core-ingest", "health-core-nutrition-queue", "health-core-nutrition-ack"):
            self.assertTrue(any(router in m for m in msgs), (router, msgs))

    def test_exact_excluded_paths_pass(self):
        for path in ("/ingest/health-connect", "/nutrition/queue", "/nutrition/ack"):
            passed, msgs = self._check(
                f"Host(`h.ravil.space`) && Path(`{path}`) && Method(`POST`)")
            self.assertTrue(passed, (path, msgs))

    def test_rejects_unsafe_rules(self):
        bad = [
            "Host(`h.ravil.space`)",                                      # no path
            "Host(`h.ravil.space`) && Path(`/v1/status`)",                # path not excluded
            "Host(`h.ravil.space`) && PathPrefix(`/ingest/health-connect`)",
            "Host(`h.ravil.space`) && PathRegexp(`^/ingest/.*`)",
            "Host(`h.ravil.space`) && Path(`/ingest/health-connect`) || Path(`/v1`)",
            "Host(`h.ravil.space`) && !Path(`/ingest/health-connect`)",
            "Host(`h.ravil.space`) && Path(`/ingest/health-connect`) && Path(`/nutrition/ack`)",
            "Path(`/ingest/health-connect`)",                             # no host
            "Host(`h.ravil.space`) && Path(`/ingest/health-connect/x`)",
        ]
        for rule in bad:
            passed, msgs = self._check(rule)
            self.assertFalse(passed, (rule, msgs))

    def test_every_router_is_checked(self):
        passed, _ = self._check([
            "traefik.http.routers.ok.rule=Host(`h.ravil.space`) && Path(`/ingest/health-connect`)",
            "traefik.http.routers.api.rule=Host(`h.ravil.space`) && PathPrefix(`/v1`)",
        ])
        self.assertFalse(passed)

    def test_no_routers_fails_closed(self):
        passed, msgs = self._check(["traefik.enable=true"])
        self.assertFalse(passed)
        self.assertTrue(any("CLOSED" in m for m in msgs), msgs)

    def test_missing_file_fails(self):
        passed, _ = check_routers("/nonexistent/compose.yaml")
        self.assertFalse(passed)

    def test_messages_do_not_echo_rules(self):
        _, msgs = self._check("Host(`secret-host.ravil.space`) && PathPrefix(`/v1`)")
        self.assertFalse(any("secret-host" in m or "/v1" in m for m in msgs), msgs)

    def test_cli_router_failure_blocks_gate(self):
        with tempfile.NamedTemporaryFile(mode="w", suffix=".yaml", delete=False) as f:
            f.write("services:\n  app:\n    labels:\n"
                    "      - \"traefik.http.routers.r.rule=Host(`h`) && PathPrefix(`/`)\"\n")
            fpath = f.name
        try:
            result = subprocess.run(
                [sys.executable, str(_GATE_SCRIPT),
                 "--source", str(_REPO_ROOT / "komodo/stacks/traefik/compose.yaml"),
                 "--ssh-fixture", str(_FIXTURES_DIR / "ssh_ok.txt"),
                 "--routers", fpath],
                capture_output=True, text=True, timeout=30,
            )
            self.assertNotEqual(result.returncode, 0, result.stdout)
        finally:
            os.unlink(fpath)

    def test_deploy_workflow_gates_health_core(self):
        wf = (_REPO_ROOT / ".github/workflows/komodo-deploy.yaml").read_text()
        gate = wf.find("gate_privacy_check --routers komodo/stacks/health-core/compose.yaml")
        self.assertGreater(gate, -1)
        # The gate result must skip the deploy: it sits before the generic deploy call
        self.assertLess(gate, wf.find('deploy_and_wait "$STACK"'))

    def test_nightly_workflow_checks_health_core_routers(self):
        wf = (_REPO_ROOT / ".github/workflows/privacy-gate.yaml").read_text()
        self.assertIn("--routers komodo/stacks/health-core/compose.yaml", wf)



# ── Stage 2: Hermes exclusions ignoreURLs[3..5] are required (source AND live) ──

# Values as Docker stores them (after Compose `$$` -> `$`); what the live check reads.
_HERMES_LIVE = {
    3: r"^/(login|(api/)?auth(/[^?]*)?)(\?.*)?$",
    4: r"^/api/(ws|pty|console|pub|events|host-terminal|display/ws|audio/(transcribe|speak)-stream)(\?.*)?$",
    5: r"^/api/(webapp/socket-ticket|files/(ticket|download|stream)|fs/download|(relay|plugins)/[^?]*)(\?.*)?$",
}
_HEALTH_LIVE = {
    0: r"^/ingest/health-connect(\?.*)?$",
    1: r"^/nutrition/queue(\?.*)?$",
    2: r"^/nutrition/ack(\?.*)?$",
    6: r"^/nutrition/meals(/cancel)?(\?.*)?$",
    7: r"^/nutrition/[^?]*(\?.*)?$",
}
_EVIDENCE_OK = {
    "qp_drop": "true", "hd_drop": "true",
    "qp_override": "false", "hd_override": "false",
    "qp_conflict": "false", "hd_conflict": "false",
    "qp_dup_drop": "false", "hd_dup_drop": "false",
}
_TRAEFIK_COMPOSE = _REPO_ROOT / "komodo/stacks/traefik/compose.yaml"


def _healthy_live(**overrides):
    """Healthy stage-2 SSH KEY=VALUE output; override=None drops the key."""
    data = {"running": "true"}
    for i, v in sorted({**_HEALTH_LIVE, **_HERMES_LIVE}.items()):
        data[f"ignoreURLs[{i}]"] = v
    data.update(_EVIDENCE_OK)
    for k, v in overrides.items():
        if v is None:
            data.pop(k, None)
        else:
            data[k] = v
    return "".join(f"{k}={v}\n" for k, v in data.items())


def _check_live_text(text):
    with tempfile.NamedTemporaryFile(mode="w", suffix=".txt", delete=False) as f:
        f.write(text)
        fpath = f.name
    try:
        return check_live(host="(fixture)", fixture_path=fpath)
    finally:
        os.unlink(fpath)


def _check_source_text(text):
    with tempfile.NamedTemporaryFile(mode="w", suffix=".yaml", delete=False) as f:
        f.write(text)
        fpath = f.name
    try:
        return check_source(fpath)
    finally:
        os.unlink(fpath)


class TestHermesStage2Requirements(unittest.TestCase):
    def test_required_set_is_exactly_zero_to_seven(self):
        self.assertEqual([s for s, _, _, _ in _REQUIRED_IGNORE_URLS],
                         [f"ignoreURLs[{i}]" for i in range(8)])

    def test_required_patterns_exact(self):
        expected = {**_HEALTH_LIVE, **_HERMES_LIVE}
        for i, (_, pattern, pos, neg) in enumerate(_REQUIRED_IGNORE_URLS):
            with self.subTest(i=i):
                self.assertEqual(pattern, expected[i])
                self.assertTrue(pos and neg, "positive and negative samples required")

    def test_hermes_samples_are_synthetic(self):
        for _, _, pos, neg in _REQUIRED_IGNORE_URLS[3:6]:
            for url in pos + neg:
                for m in re.findall(r"(?:ticket|token|code|state)=([^&]*)", url):
                    self.assertTrue(m.startswith("SYNTHETIC-"), url)


class TestHermesStage2Source(unittest.TestCase):
    def _without(self, idx):
        lines = _TRAEFIK_COMPOSE.read_text().splitlines()
        out = [l for l in lines if f"ignoreURLs[{idx}]=" not in l]
        self.assertEqual(len(out), len(lines) - 1)
        return "\n".join(out)

    def test_actual_compose_passes(self):
        ok, msgs = check_source(str(_TRAEFIK_COMPOSE))
        self.assertTrue(ok, "\n".join(msgs))
        for i in (3, 4, 5):
            self.assertTrue(any(f"OK  ignoreURLs[{i}]" in m for m in msgs), msgs)

    def test_absent_label_fails(self):
        for idx in (3, 4, 5):
            with self.subTest(idx=idx):
                ok, msgs = _check_source_text(self._without(idx))
                self.assertFalse(ok)
                self.assertTrue(any(f"missing label" in m and f"ignoreURLs[{idx}]" in m
                                    for m in msgs), msgs)

    def test_commented_label_fails(self):
        text = _TRAEFIK_COMPOSE.read_text().replace(
            '      - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[4]=',
            '      # - "traefik.http.middlewares.umami.plugin.umami-feeder.ignoreURLs[4]=')
        ok, _ = _check_source_text(text)
        self.assertFalse(ok)

    def test_tampered_label_fails(self):
        tampers = {
            3: ("(api/)?auth(/[^?]*)?", "(api/)?auth"),          # drops /auth/** subpaths
            4: ("|pty|", "|"),                                     # drops /api/pty
            5: ("(\\\\?.*)?$$", "$$"),                             # drops query support
        }
        for idx, (old, new) in tampers.items():
            with self.subTest(idx=idx):
                text = _TRAEFIK_COMPOSE.read_text()
                line = next(l for l in text.splitlines() if f"ignoreURLs[{idx}]=" in l)
                self.assertIn(old, line)
                ok, msgs = _check_source_text(text.replace(line, line.replace(old, new, 1)))
                self.assertFalse(ok, msgs)

    def test_too_broad_label_fails(self):
        text = _TRAEFIK_COMPOSE.read_text()
        line = next(l for l in text.splitlines() if "ignoreURLs[5]=" in l)
        broad = line.split("ignoreURLs[5]=")[0] + 'ignoreURLs[5]=^/api/.*$$"'
        ok, _ = _check_source_text(text.replace(line, broad))
        self.assertFalse(ok)

    def test_old_only_compose_fails(self):
        text = "\n".join(l for l in _TRAEFIK_COMPOSE.read_text().splitlines()
                         if not any(f"ignoreURLs[{i}]=" in l for i in (3, 4, 5)))
        ok, _ = _check_source_text(text)
        self.assertFalse(ok)

    def test_failure_messages_do_not_echo_values(self):
        text = _TRAEFIK_COMPOSE.read_text()
        line = next(l for l in text.splitlines() if "ignoreURLs[3]=" in l)
        leaked = line.split("ignoreURLs[3]=")[0] + 'ignoreURLs[3]=^/SYNTHETIC-LEAK-MARKER$$"'
        ok, msgs = _check_source_text(text.replace(line, leaked))
        self.assertFalse(ok)
        self.assertFalse(any("SYNTHETIC-LEAK-MARKER" in m for m in msgs), msgs)


class TestHermesStage2Live(unittest.TestCase):
    def test_healthy_passes(self):
        ok, msgs = _check_live_text(_healthy_live())
        self.assertTrue(ok, "\n".join(msgs))

    def test_ok_fixture_carries_hermes_labels(self):
        text = (_FIXTURES_DIR / "ssh_ok.txt").read_text()
        for i, v in _HERMES_LIVE.items():
            self.assertIn(f"ignoreURLs[{i}]={v}\n", text)

    def test_stale_live_only_old_labels_fails(self):
        """A Traefik without the Hermes exclusions must block the Hermes route."""
        for empty in (True, False):
            with self.subTest(empty_values=empty):
                drop = {f"ignoreURLs[{i}]": ("" if empty else None) for i in (3, 4, 5)}
                ok, msgs = _check_live_text(_healthy_live(**drop))
                self.assertFalse(ok)
                for i in (3, 4, 5):
                    self.assertTrue(any(f"FAIL live ignoreURLs[{i}]" in m for m in msgs), msgs)

    def test_stale_live_fixture_fails(self):
        ok, msgs = check_live(host="(fixture)",
                              fixture_path=str(_FIXTURES_DIR / "ssh_hermes_stale_live.txt"))
        self.assertFalse(ok)
        self.assertTrue(any("FAIL live ignoreURLs[3]" in m for m in msgs), msgs)

    def test_each_absent_label_fails(self):
        for i in (3, 4, 5):
            for value in (None, ""):
                with self.subTest(i=i, value=value):
                    ok, _ = _check_live_text(_healthy_live(**{f"ignoreURLs[{i}]": value}))
                    self.assertFalse(ok)

    def test_tampered_label_fails(self):
        tampered = {
            3: r"^/(login|auth)(\?.*)?$",
            4: r"^/api/ws(\?.*)?$",
            5: r"^/api/.*$",
        }
        for i, v in tampered.items():
            with self.subTest(i=i):
                ok, msgs = _check_live_text(_healthy_live(**{f"ignoreURLs[{i}]": v}))
                self.assertFalse(ok)
                self.assertTrue(any(f"FAIL live ignoreURLs[{i}]" in m for m in msgs), msgs)

    def test_suffix_appended_label_fails(self):
        ok, _ = _check_live_text(_healthy_live(**{"ignoreURLs[4]": _HERMES_LIVE[4] + "x"}))
        self.assertFalse(ok)

    def test_lost_query_drop_fails(self):
        for v in ("false", "error", None):
            with self.subTest(qp_drop=v):
                ok, _ = _check_live_text(_healthy_live(qp_drop=v))
                self.assertFalse(ok)

    def test_lost_header_drop_fails(self):
        for v in ("false", "error", None):
            with self.subTest(hd_drop=v):
                ok, _ = _check_live_text(_healthy_live(hd_drop=v))
                self.assertFalse(ok)

    def test_stopped_container_fails(self):
        for v in ("false", "", None):
            with self.subTest(running=v):
                ok, msgs = _check_live_text(_healthy_live(running=v))
                self.assertFalse(ok)
                self.assertTrue(any("not running" in m for m in msgs), msgs)

    def test_stopped_fixture_has_healthy_labels(self):
        text = (_FIXTURES_DIR / "ssh_stopped.txt").read_text()
        self.assertIn("running=false\n", text)
        for i, v in _HERMES_LIVE.items():
            self.assertIn(f"ignoreURLs[{i}]={v}\n", text)

    def test_duplicate_hermes_key_fails_closed(self):
        text = _healthy_live() + f"ignoreURLs[3]={_HERMES_LIVE[3]}\n"
        ok, msgs = _check_live_text(text)
        self.assertFalse(ok)
        self.assertTrue(any("duplicate" in m.lower() for m in msgs), msgs)

    def test_failure_messages_do_not_echo_values(self):
        ok, msgs = _check_live_text(_healthy_live(**{"ignoreURLs[5]": "^/SYNTHETIC-LEAK-MARKER$"}))
        self.assertFalse(ok)
        self.assertFalse(any("SYNTHETIC-LEAK-MARKER" in m for m in msgs), msgs)


class TestHermesStage2Extraction(unittest.TestCase):
    """Run the real extraction script against a fake `docker` (no real Docker/SSH)."""

    _FAKE = r"""
case "$*" in
  *'.State.Running'*) echo "${FAKE_RUNNING:-true}" ;;
  *'json .Config.Cmd'*) echo '["--accesslog=true","--accesslog.fields.queryparameters.defaultmode=drop","--accesslog.fields.headers.defaultmode=drop"]' ;;
  *'ignoreURLs[0]'*) echo '^/ingest/health-connect(\?.*)?$' ;;
  *'ignoreURLs[1]'*) echo '^/nutrition/queue(\?.*)?$' ;;
  *'ignoreURLs[2]'*) echo '^/nutrition/ack(\?.*)?$' ;;
  *'ignoreURLs[3]'*) [ -n "$FAKE_STALE" ] || echo '^/(login|(api/)?auth(/[^?]*)?)(\?.*)?$' ;;
  *'ignoreURLs[4]'*) [ -n "$FAKE_STALE" ] || echo '^/api/(ws|pty|console|pub|events|host-terminal|display/ws|audio/(transcribe|speak)-stream)(\?.*)?$' ;;
  *'ignoreURLs[5]'*) [ -n "$FAKE_STALE" ] || echo '^/api/(webapp/socket-ticket|files/(ticket|download|stream)|fs/download|(relay|plugins)/[^?]*)(\?.*)?$' ;;
  *'ignoreURLs[6]'*) echo '^/nutrition/meals(/cancel)?(\?.*)?$' ;;
  *'ignoreURLs[7]'*) echo '^/nutrition/[^?]*(\?.*)?$' ;;
  *'.Config.Labels'*) echo '' ;;
  *) echo "unexpected docker call" >&2; exit 1 ;;
esac
"""

    def _extract(self, **env_extra):
        from privacy_gate_check import _SSH_EXTRACT_SCRIPT
        import shutil
        tmpdir = tempfile.mkdtemp(prefix="test_fakedk_")
        try:
            fake = os.path.join(tmpdir, "docker")
            with open(fake, "w") as f:
                f.write("#!/bin/bash\n" + self._FAKE)
            os.chmod(fake, 0o700)
            env = dict(os.environ, PATH=tmpdir + ":" + os.environ.get("PATH", ""), **env_extra)
            r = subprocess.run(["bash", "-s"], input=_SSH_EXTRACT_SCRIPT, capture_output=True,
                               text=True, timeout=15, env=env)
            self.assertEqual(r.returncode, 0, r.stderr)
            return r.stdout
        finally:
            shutil.rmtree(tmpdir, ignore_errors=True)

    def test_script_extracts_only_allowlisted_keys(self):
        from privacy_gate_check import _parse_ssh_output
        data, dups = _parse_ssh_output(self._extract().splitlines())
        self.assertFalse(dups)
        self.assertEqual(set(data), {"running", *(f"ignoreURLs[{i}]" for i in range(8)),
                                     *_EVIDENCE_OK})

    def test_script_reads_labels_by_exact_key(self):
        from privacy_gate_check import _SSH_EXTRACT_SCRIPT
        for i in range(8):
            self.assertIn("_label 'traefik.http.middlewares.umami.plugin.umami-feeder."
                          f"ignoreURLs[{i}]'", _SSH_EXTRACT_SCRIPT)
        self.assertNotIn("{{json .Config.Labels}}", _SSH_EXTRACT_SCRIPT)
        self.assertNotIn(".Config.Env", _SSH_EXTRACT_SCRIPT)
        self.assertNotIn("docker logs", _SSH_EXTRACT_SCRIPT)

    def test_healthy_fake_docker_passes_live(self):
        ok, msgs = _check_live_text(self._extract())
        self.assertTrue(ok, "\n".join(msgs))

    def test_stale_fake_docker_fails_live(self):
        ok, msgs = _check_live_text(self._extract(FAKE_STALE="1"))
        self.assertFalse(ok)
        for i in (3, 4, 5):
            self.assertTrue(any(f"FAIL live ignoreURLs[{i}]" in m for m in msgs), msgs)

    def test_stopped_fake_docker_fails_live(self):
        ok, msgs = _check_live_text(self._extract(FAKE_RUNNING="false"))
        self.assertFalse(ok)


class TestHermesStage2CLI(unittest.TestCase):
    def _run(self, fixture):
        return subprocess.run(
            [sys.executable, str(_GATE_SCRIPT), "--source", str(_TRAEFIK_COMPOSE),
             "--ssh-fixture", str(fixture)],
            capture_output=True, text=True, timeout=30)

    def test_source_pass_live_fail_without_hermes_labels(self):
        r = self._run(_FIXTURES_DIR / "ssh_hermes_stale_live.txt")
        self.assertNotEqual(r.returncode, 0, r.stdout)
        self.assertIn("Source check: PASSED", r.stdout)
        self.assertIn("Live check (fixture): FAILED", r.stdout)
        self.assertIn("FAIL live ignoreURLs[3]", r.stdout)
        self.assertNotIn("cannot read SSH fixture", r.stdout)
        self.assertIn("GATE FAILED", r.stdout)

    def test_healthy_passes(self):
        r = self._run(_FIXTURES_DIR / "ssh_ok.txt")
        self.assertEqual(r.returncode, 0, r.stdout + r.stderr)


class TestRouterCheckStaysHealthOnly(unittest.TestCase):
    """Hermes exclusions must not widen what health-core routers may serve."""

    def test_hermes_paths_not_accepted_for_routers(self):
        for path in ("/login", "/api/ws", "/api/auth/me", "/api/relay/x"):
            with self.subTest(path=path):
                doc = {"services": {"app": {"labels": [
                    f"traefik.http.routers.r.rule=Host(`h.ravil.space`) && Path(`{path}`)"]}}}
                with tempfile.NamedTemporaryFile(mode="w", suffix=".yaml", delete=False) as f:
                    _yaml.safe_dump(doc, f)
                    fpath = f.name
                try:
                    ok, _ = check_routers(fpath)
                finally:
                    os.unlink(fpath)
                self.assertFalse(ok)

    def test_newer_health_core_paths_still_accepted(self):
        for path in ("/nutrition/meals/cancel", "/nutrition/goals"):
            with self.subTest(path=path):
                self.assertTrue(_path_is_excluded(path))


if __name__ == "__main__":
    unittest.main()
