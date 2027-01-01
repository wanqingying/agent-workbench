"""Offline fixtures for the model maintenance commands in agent/docs/ai-model-pricing.md."""
import json
from pathlib import Path
import runpy
import sqlite3
import tempfile
import unittest

TOOLS = Path(__file__).resolve().parents[1] / "agent/tools"


class ModelToolsTest(unittest.TestCase):
    def test_commandcode_v2_with_another_provider_first(self):
        tool = runpy.run_path(str(TOOLS / "gen-commandcode-config.py"))
        model = tool["build_entry"](
            dict(name="Sample", pin=1, pout=2, cr=0, cw=3), "example/sample",
            dict(tool_call=False, reasoning=True, release_date="2026-01-01"),
        )
        self.assertEqual(model["modelID"], "example/sample")
        self.assertFalse(model["capabilities"]["tools"])
        self.assertTrue(model["capabilities"]["reasoning"]["supported"])
        self.assertEqual(model["cost"]["cache"], {"read": 0, "write": 3})
        self.assertEqual(model["releaseDate"], "2026-01-01")
        src = '''{
  // "models": {}
  "providers": {
    "other": {"models": {}},
    "commandcode": {"models": {}}
  }
}'''
        result = tool["patch_models"](src, {"sample": model})
        self.assertIn('// "models": {}', result)
        providers = json.loads(result.replace('// "models": {}', ''))["providers"]
        self.assertEqual(providers["other"]["models"], {})
        self.assertEqual(providers["commandcode"]["models"], {"sample": model})

    def test_v2_usage_by_session_model(self):
        tool = runpy.run_path(str(TOOLS / "model-cost.py"))
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "usage #1.db"
            db = sqlite3.connect(path)
            db.executescript("""
                CREATE TABLE session_v2(model, tokens_input, tokens_output, tokens_cache_read, tokens_cache_write);
                INSERT INTO session_v2 VALUES ('one', 10, 3, 85, 5), ('two', 20, 5, 0, 0);
            """)
            db.close()
            usage = tool["measure_sessions"](path, "one")
            self.assertEqual(usage["sessions"], 1)
            self.assertEqual(usage["h"], .85)
            self.assertEqual(usage["k"], .03)
