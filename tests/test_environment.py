"""Exercise the real installer with private source, volume and machine profiles."""
import json
import os
import re
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[1]


class EnvironmentTest(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()  # Match the installer's expansion of Windows 8.3 paths.
        self.repo = self.root / "checkout"
        self.home = self.root / "config"
        for tree in ("agent", "platforms"):
            shutil.copytree(ROOT / tree, self.repo / tree, ignore=shutil.ignore_patterns("__pycache__"))
        self.env = {"PATH": os.environ["PATH"], "HOME": str(self.root), "USERPROFILE": str(self.root),
                    "XDG_CONFIG_HOME": str(self.home),
                    "XDG_DATA_HOME": str(self.root / "data"), "XDG_CACHE_HOME": str(self.root / "cache")}

    def invoke(self, action, profile="docker", success=True, replace=False):
        p = subprocess.run([sys.executable, "agent/runtime/environment.py", action, profile,
                            *(["--replace"] if replace else [])],
                           cwd=self.repo, env=self.env, capture_output=True, text=True)
        self.assertEqual(p.returncode == 0, success, p.stderr)
        return p.stdout

    def test_trial_survives_boot_and_retirement_preserves_user_files(self):
        self.env["ENVIRONMENT_REVISION"] = "factory"
        self.invoke("init")
        self.assertTrue((self.home / "opencode/skills/agent-environment/SKILL.md").exists())
        skill = Path("opencode/skills/trial/SKILL.md")
        src = self.repo / "agent" / skill
        src.parent.mkdir()
        src.write_text("test")
        self.assertIn(skill.as_posix(), json.loads(self.invoke("plan"))["replace"])
        self.assertFalse((self.home / skill).exists())
        self.invoke("apply")
        src.unlink()
        self.env["ENVIRONMENT_REVISION"] = "new-image"
        self.invoke("init")
        self.assertEqual((self.home / skill).read_text(), "test")
        self.assertEqual(json.loads((self.home / "agent-environment.json").read_text())["source"]["image"], "factory")
        personal = self.home / skill.parent / "personal"
        personal.write_text("mine")
        self.invoke("apply")
        self.assertFalse((self.home / skill).exists())
        self.assertEqual(personal.read_text(), "mine")
        self.assertEqual(json.loads(self.invoke("plan"))["replace"], [])

    def test_legacy_volume_and_profile_isolation(self):
        oc = self.home / "opencode"
        oc.mkdir(parents=True)
        (oc / "opencode.jsonc").write_text("{}")
        (oc / "auth.json").write_text("private")
        self.invoke("init")
        self.assertFalse((self.home / "agent-environment.json").exists())
        self.assertEqual((oc / "opencode.jsonc").read_text(), "{}")
        self.invoke("apply", success=False)
        self.assertEqual((oc / "opencode.jsonc").read_text(), "{}")
        self.invoke("apply", replace=True)
        self.invoke("apply", "fly", success=False)
        self.assertEqual((oc / "auth.json").read_text(), "private")

    def test_boot_conflicts_and_interrupted_init(self):
        skill = self.home / "opencode/skills/agent-environment/SKILL.md"
        skill.parent.mkdir(parents=True)
        skill.write_text("mine")
        self.invoke("init")
        self.assertEqual(skill.read_text(), "mine")
        self.assertFalse((self.home / "agent-environment.json").exists())
        skill.unlink()
        (self.home / "agent-environment.json").write_text('{"profile":"docker","initializing":true}')
        shutil.copyfile(self.repo / "agent/opencode/AGENTS.md", self.home / "opencode/local.md")
        self.invoke("init")
        self.assertTrue(skill.exists())
        skill.write_text("local")
        self.invoke("apply", success=False)
        self.assertEqual(skill.read_text(), "local")
        self.assertIn("opencode/skills/agent-environment/SKILL.md", json.loads(self.invoke("plan"))["conflicts"])

    def test_windows_preserves_unmanaged_files_and_modified_legacy_skill(self):
        oc = self.home / "opencode"
        exe = self.root / ".local/bin/windows-mcp.exe"
        exe.parent.mkdir(parents=True)
        exe.touch()
        files = [".env", "secrets/neon-api-key", "plugins/codegraph/index.ts", "skills/decide/SKILL.md"]
        for name in files:
            path = oc / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("personal")
        plan = json.loads(self.invoke("plan", "windows"))
        self.assertIn("opencode/plugins/codegraph", plan["reviewOnly"])
        self.assertIn("opencode/skills/decide/", plan["reviewOnly"])
        self.invoke("apply", "windows", replace=True)
        cfg = json.loads((oc / "opencode.jsonc").read_text(encoding="utf-8"))
        self.assertEqual(cfg["worktree"]["directory"], "E:/code/github/worktrees")
        self.assertEqual(cfg["mcp"]["servers"]["windows-mcp"]["command"], [str(exe), "serve"])
        self.assertIn("image", cfg["providers"]["gptge"]["models"]["claude-opus-5-5"]["capabilities"]["input"])
        for name in files:
            self.assertEqual((oc / name).read_text(), "personal")
        self.assertFalse(json.loads(self.invoke("plan", "windows"))["replace"])

    def test_invalid_skill_platforms_stop_before_writes(self):
        entry = self.repo / "agent/opencode/skills/blender/SKILL.md"
        for value in ("[]", "[windows, typo]", "windows", "", "[fly]\n  platforms: [windows]"):
            with self.subTest(value=value):
                entry.write_text(f"---\nmetadata:\n  platforms: {value}\n---\n")
                self.invoke("apply", success=False)
                self.assertFalse(self.home.exists())

    def test_platform_composition_and_remote_client(self):
        skills = self.repo / "agent/opencode/skills"
        for name, declaration in {
            "containers": "[docker]",
            "only-railway": "\n    - railway",
            "desktops": '["windows", macos]',
        }.items():
            (skills / name).mkdir()
            (skills / name / "SKILL.md").write_text(
                f"---\nmetadata:\n  platforms: {declaration}\n---\nexample:\n  platforms: [unknown]\n")
            (skills / name / "helper.py").touch()
        for profile in ("windows", "macos", "docker", "fly", "railway"):
            with self.subTest(profile=profile):
                home = self.root / profile
                self.env["XDG_CONFIG_HOME"] = str(home)
                self.invoke("apply", profile)
                for path in ("plugins/bitwarden/index.ts", "plugins/bitwarden/terminal.ts",
                             "plugins/bitwarden/vault.ts", "bin/bw-personal.py"):
                    self.assertTrue((home / "opencode" / path).is_file(), path)
                bw = json.loads((home / "opencode/bin/bitwarden.json").read_text())
                self.assertEqual(bw["container"], profile not in ("windows", "macos"))
                self.assertEqual(bw["version"], json.loads((self.repo / "agent/runtime/versions.json").read_text())["bitwarden_cli"])
                cfg = json.loads((home / "opencode/opencode.jsonc").read_text())
                servers = cfg["mcp"]["servers"]
                # Simulate missing CLIs so the exit code is independent of the test host.
                with patch.dict(self.env, PATH=str(self.root / "empty-bin")):
                    report = json.loads(self.invoke("check", profile, success=False))
                self.assertEqual(report["defined"], report["onDisk"])
                for name, expected in {
                    "containers": profile in ("docker", "fly", "railway"),
                    "only-railway": profile == "railway",
                    "desktops": profile in ("windows", "macos"),
                }.items():
                    self.assertEqual(name in report["defined"]["skills"], expected, name)
                    self.assertEqual((home / "opencode/skills" / name / "helper.py").exists(), expected, name)
                self.assertIn("lark-doc", report["defined"]["skills"])
                self.assertEqual(report["defined"]["mcp"], sorted(servers))
                self.assertEqual(report["defined"]["packages"], cfg["plugins"])
                self.assertTrue(cfg["plugins"][-2].startswith("@cortexkit/opencode-magic-context@"))
                self.assertEqual(cfg["plugins"][-1], (home / "opencode/lib/context-reduce").as_posix())
                self.assertTrue((home / "opencode/lib/context-reduce/index.ts").is_file())
                self.assertTrue((home / "opencode/lib/context-reduce.ts").is_file())
                self.assertEqual("blender" in report["defined"]["skills"], profile == "windows")
                self.assertEqual((home / "opencode/skills/blender").exists(), profile == "windows")
                self.assertEqual("clash-verge" in report["defined"]["skills"], profile == "windows")
                self.assertEqual("codegraph" in report["defined"]["plugins"], profile not in ("windows", "macos"))
                guide = home / "opencode/instructions/personal-knowledge-memory.md"
                self.assertIn(guide.as_posix(), cfg["instructions"])
                self.assertIn("memory_search", guide.read_text(encoding="utf-8"))
                mc = json.loads(re.sub(r"^[ \t]*//.*$", "", (home / "cortexkit/magic-context.jsonc").read_text(encoding="utf-8"), flags=re.M))
                self.assertTrue(mc["enabled"] and mc["compaction"]["enabled"])
                self.assertFalse(cfg["compaction"]["auto"])
                self.assertFalse(mc["memory"]["enabled"])
                self.assertFalse(mc["memory"]["auto_search"]["enabled"])
                self.assertFalse(mc["memory"]["auto_promote"])
                self.assertEqual([k for k, task in mc["dreamer"]["tasks"].items() if task["schedule"]],
                                 ["evaluate-smart-notes"])
                self.assertEqual("oauth" in servers["posthog"], profile in ("railway", "windows"))
                self.assertEqual("knowledge" in servers, profile != "railway")
                missing = json.loads(self.invoke("plan", profile))["missingClients"]
                self.assertEqual("personal-knowledge-memory" in report["defined"]["plugins"], profile == "railway")
                self.assertEqual((home / "opencode/plugins/personal-knowledge-memory/admin/SKILL.md").is_file(), profile == "railway")
                if profile == "railway":
                    self.assertEqual(missing, [])
                else:
                    self.assertEqual(missing, ["MEMORY_DEVICE_TOKEN"])
                    self.assertTrue(servers["knowledge"]["url"].endswith("/mcp"))
                    self.assertFalse(servers["knowledge"]["oauth"])
                    self.assertEqual(servers["knowledge"]["headers"]["Authorization"],
                                     "Bearer {env:MEMORY_DEVICE_TOKEN}")
                    self.env["MEMORY_DEVICE_TOKEN"] = "test-device-only"
                    self.assertEqual(json.loads(self.invoke("plan", profile))["missingClients"], [])
                    del self.env["MEMORY_DEVICE_TOKEN"]
                if profile == "windows":
                    self.assertEqual(servers["posthog"]["oauth"], {"callback_port": 34569})
                    self.assertNotIn("windows-mcp", servers)
                    (home / "opencode/.env").write_text('MEMORY_DEVICE_TOKEN="test-device-only"\n')
                    self.assertEqual(json.loads(self.invoke("plan", profile))["missingClients"], [])
                if profile in ("windows", "macos"):
                    self.assertNotIn("/workspace", str(cfg))
                    self.assertFalse((home / "opencode/plugins/codegraph").exists())
                self.assertTrue((home / "opencode/docs/railway-cli.md").is_file())
                oc = home / "opencode"
                prompt = (oc / "AGENTS.md").read_text(encoding="utf-8")
                self.assertIn((oc / "docs").as_posix() + "/", prompt)
                self.assertNotIn("$XDG_CONFIG_HOME/opencode/docs/", prompt)
                platform = profile if profile in ("windows", "macos") else "docker"
                suffix = self.repo / "platforms" / platform / "instructions.md"
                self.assertTrue(prompt.endswith(suffix.read_text(encoding="utf-8")))
                for page in [oc / "docs/README.md", *(oc / "skills").glob("*/SKILL.md")]:
                    text = page.read_text(encoding="utf-8")
                    for ref in re.findall(r"\]\(([^)#\s]+)", text):
                        if "://" not in ref:
                            target = (page.parent / ref).resolve()
                            self.assertTrue(target.is_relative_to(oc.resolve()) and target.is_file(),
                                            f"{profile}: {page.name} -> {target}")

    def test_disable_mcp(self):
        (self.repo / "platforms/docker/config.json").write_text('{"disableMcp":["neon","knowledge"]}')
        self.invoke("apply")
        cfg = json.loads((self.home / "opencode/opencode.jsonc").read_text())
        self.assertNotIn("neon", cfg["mcp"]["servers"])
        self.assertNotIn("knowledge", cfg["mcp"]["servers"])
        self.assertNotIn("instructions", cfg)
        self.assertFalse((self.home / "opencode/instructions/personal-knowledge-memory.md").exists())

    def test_invalid_input_and_symlink_do_not_write(self):
        self.invoke("init")
        prompt = self.home / "opencode/AGENTS.md"
        prompt.write_text("local")
        cfg = self.repo / "agent/opencode/opencode.jsonc"
        original = cfg.read_bytes()
        cfg.write_text("{")
        self.invoke("apply", success=False)
        self.assertEqual(prompt.read_text(), "local")
        cfg.write_bytes(original)
        other = self.root / "outside"
        other.write_text("keep")
        prompt.unlink()
        prompt.symlink_to(other)
        self.invoke("apply", success=False)
        self.assertEqual(other.read_text(), "keep")

    def test_dirty_source_is_separate_from_base(self):
        def git(*args):
            subprocess.run(["git", *args], cwd=self.repo, env=self.env, check=True, capture_output=True)
        git("init")
        git("add", "agent", "platforms")
        git("-c", "user.name=test", "-c", "user.email=test@example.org", "commit", "-m", "fixture")
        self.invoke("init")
        (self.repo / "agent/opencode/AGENTS.md").write_text("trial")
        self.invoke("apply")
        state = json.loads((self.home / "agent-environment.json").read_text())
        self.assertFalse(state["base"]["dirty"])
        self.assertTrue(state["source"]["dirty"])
        self.assertEqual(state["base"]["commit"], state["source"]["commit"])
