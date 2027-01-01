"""Exercise first start and restart with synthetic passwords."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class FlyAccess(unittest.TestCase):
    def test_access(self):
        with tempfile.TemporaryDirectory() as d:
            env = dict(XDG_CONFIG_HOME=d, PATH=os.environ["PATH"])
            def invoke(*args, **extra):
                return subprocess.run([sys.executable, "-I", "platforms/fly/access.py", *args],
                                      env={**env, **extra}, capture_output=True)
            self.assertNotEqual(invoke("save").returncode, 0)
            pair = dict(OPENCHAMBER_UI_PASSWORD="fixture", OPENCODE_SERVER_PASSWORD="z"*32)
            result = invoke("save", **pair)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertNotIn(b"fixture", result.stdout)
            self.assertNotEqual(invoke("save", **pair).returncode, 0)
            check = ("import os,sys;sys.exit(int(os.environ['OPENCHAMBER_UI_PASSWORD']!=sys.argv[1]"
                     " or os.environ['OPENCODE_SERVER_PASSWORD']!='z'*32))")
            self.assertEqual(invoke(sys.executable, "-c", check, "fixture").returncode, 0)
            self.assertEqual(invoke(sys.executable, "-c", check, "override",
                                    OPENCHAMBER_UI_PASSWORD="override").returncode, 0)
            (Path(d) / "secrets/fly-access.json").chmod(0o644)
            self.assertNotEqual(invoke(sys.executable, "-c", "pass").returncode, 0)
