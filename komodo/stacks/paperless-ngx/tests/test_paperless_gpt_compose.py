import json
import unittest
from pathlib import Path

import yaml


class PaperlessGPTComposeTests(unittest.TestCase):
    def test_retry_guards_and_ocr_model_bounds(self):
        compose = yaml.safe_load((Path(__file__).resolve().parents[1] / "compose.yaml").read_text())
        service = compose["services"]["paperless-gpt"]
        self.assertEqual(service["image"], "icereed/paperless-gpt:v0.31.0")
        env = service["environment"]
        expected = {
            "OCR_MAX_RETRIES": "1",
            "AUTO_TAG_MAX_RETRIES": "1",
            "VISION_LLM_MAX_RETRIES": "0",
            "LLM_MAX_RETRIES": "1",
            "OCR_PROVIDER": "llm",
            "LLM_PROVIDER": "openai",
            "LLM_MODEL": "openai/gpt-6-luna",
            "VISION_LLM_PROVIDER": "openai",
            "VISION_LLM_MODEL": "openai/gpt-6.1-terra",
            "OCR_LIMIT_PAGES": "5",
            "IMAGE_MAX_TOTAL_PIXELS": "10000000",
            "VISION_LLM_MAX_TOKENS": "16384",
        }
        self.assertNotIn("LLM_MAX_TOKENS", env)
        for key, value in expected.items():
            with self.subTest(key=key):
                self.assertEqual(env.get(key), value)


class PaperlessWebserverAllowedHostsTests(unittest.TestCase):
    def test_internal_service_hostname_is_allowed(self):
        # paperless-gpt and the password watchdog call http://webserver:8000;
        # Django rejects that Host header (HTTP 400) unless it is allowed.
        compose = yaml.safe_load((Path(__file__).resolve().parents[1] / "compose.yaml").read_text())
        env = compose["services"]["webserver"]["environment"]
        self.assertEqual(env.get("PAPERLESS_URL"), "https://paperless.ravil.space")
        hosts = [h.strip() for h in str(env.get("PAPERLESS_ALLOWED_HOSTS", "")).split(",")]
        self.assertNotIn("*", hosts)
        for host in ("paperless.ravil.space", "localhost", "webserver"):
            with self.subTest(host=host):
                self.assertIn(host, hosts)


class PaperlessNativeAITests(unittest.TestCase):
    def test_native_ai_uses_local_embeddings(self):
        compose = yaml.safe_load((Path(__file__).resolve().parents[1] / "compose.yaml").read_text())
        env = compose["services"]["webserver"]["environment"]
        self.assertEqual(env.get("PAPERLESS_AI_ENABLED"), "true")
        self.assertEqual(env.get("PAPERLESS_AI_LLM_EMBEDDING_BACKEND"), "huggingface")
        self.assertEqual(json.loads(env["PAPERLESS_AI_LLM_EXTRA_PARAMS"]), {"reasoning_effort": "none"})


if __name__ == "__main__":
    unittest.main()
