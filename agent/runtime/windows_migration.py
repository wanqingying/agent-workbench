"""Windows desktop integrations and migration from win10-compat."""
from hashlib import sha256
import os
from pathlib import Path


def desktop_settings(cfg):
    programs = Path(os.environ.get("ProgramFiles") or r"C:\Program Files")
    manager = "Mister Download Manager/misterdownloadmanager-mcp.exe"
    for name, paths, args in (
        ("argus", [programs / "Argus/argus.exe"], ["--mcp"]),
        ("windows-mcp", [Path.home() / ".local/bin/windows-mcp.exe"], ["serve"]),
        ("misterdownloadmanager", [programs / manager, Path("E:/Program Files") / manager], []),
    ):
        exe = next((p for p in paths if p.is_absolute() and p.is_file()), None)
        if exe:
            cfg["mcp"]["servers"][name] = {"type": "local", "command": [str(exe), *args]}
    cfg["mcp"]["servers"]["posthog"]["oauth"] = {"callback_port": 34569}
    # Keep image attachments available in this desktop's OpenChamber model picker.
    inputs = cfg["providers"]["gptge"]["models"]["claude-opus-5-5"]["capabilities"]["input"]
    if "image" not in inputs:
        inputs.append("image")


def retired(target):
    root = "opencode/skills/decide/"
    hashes = {
        "SKILL.md": "9df27d9b0d5fd5d784ac5a19cc5ccef5c29141bda4d5ae551089507e1196a980",
        "assets/round.html": "ad67a04023d7e11fdf60f27e603717bd45e9b7b47a0fd33e4a2cdc6e55976cd1",
        "scripts/render-round.cjs": "6a1f2e700b0d78b2c7197bbfdbf37f146f850e57972c43880fe8c43e0c8320ae",
    }
    review = [name for name in ("opencode/plugins/codegraph",
                                "opencode/skills/answer-me-with-html", "opencode/opencode.json")
              if target(name).exists()]
    if not target(root + "SKILL.md").exists():
        return [], review
    for name, expected in hashes.items():
        path = target(root + name)
        if not path.is_file() or sha256(path.read_bytes().replace(b"\r\n", b"\n")).hexdigest() != expected:
            return [], review + [root]
    return [root + name for name in hashes], review
