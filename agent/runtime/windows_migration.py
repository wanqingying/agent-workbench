"""Recognize the retired decide skill shipped by win10-compat db4a089."""
from hashlib import sha256


def retired(target):
    root = "opencode/skills/decide/"
    hashes = {
        "SKILL.md": "9df27d9b0d5fd5d784ac5a19cc5ccef5c29141bda4d5ae551089507e1196a980",
        "assets/round.html": "ad67a04023d7e11fdf60f27e603717bd45e9b7b47a0fd33e4a2cdc6e55976cd1",
        "scripts/render-round.cjs": "6a1f2e700b0d78b2c7197bbfdbf37f146f850e57972c43880fe8c43e0c8320ae",
    }
    review = [name for name in ("opencode/plugins/codegraph", "opencode/plugins/bitwarden",
                                "opencode/skills/answer-me-with-html", "opencode/opencode.json")
              if target(name).exists()]
    if not target(root + "SKILL.md").exists():
        return [], review
    for name, expected in hashes.items():
        path = target(root + name)
        if not path.is_file() or sha256(path.read_bytes().replace(b"\r\n", b"\n")).hexdigest() != expected:
            return [], review + [root]
    return [root + name for name in hashes], review
