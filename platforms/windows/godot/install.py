"""Install project-local OpenCode integration for the existing Win10 Godot lab."""
import hashlib
import json
from pathlib import Path
import platform
import sys

ROOT = Path('E:/APPS/godot/agent-lab')
SOURCE = Path(__file__).resolve().parent
OLD_SKILL = '4f1f7cebcc8022390367f4fa636ecf10114bad951922ebab6aef6c289e626232'


def install(root):
    if sys.platform != 'win32' or platform.win32_ver()[0] != '10' or sys.getwindowsversion().product_type != 1:
        raise SystemExit('Windows 10 desktop required')
    exe = root / '.packages/venv/Scripts/godot-ai.exe'
    if not exe.is_file() or 'res://addons/godot_ai/plugin.cfg' not in (root / 'project.godot').read_text('utf8'):
        raise SystemExit('Install Godot AI and enable its editor plugin first')
    local = root / '.opencode'
    config = local / 'opencode.json'
    if config.with_suffix('.jsonc').exists():
        raise SystemExit('Existing JSONC: merge manually')
    server = {'type': 'local', 'command': [str(exe), 'attach', '--disable-telemetry']}
    settings = {'$schema': 'https://opencode.ai/config.json', 'mcp': {'servers': {'godot-ai': server}}}
    skill = local / 'skills/godot/SKILL.md'
    files = {skill: (SOURCE / 'SKILL.md').read_bytes(),
             local / 'playtest.py': (SOURCE / 'playtest.py').read_bytes(),
             config: (json.dumps(settings, indent=2) + '\n').encode()}
    for path, content in files.items():
        if not path.resolve().is_relative_to(root.resolve()):
            raise SystemExit(f'Outside project: {path}')
        if path.exists() and path.read_bytes() != content:
            if path != skill or hashlib.sha256(path.read_bytes()).hexdigest() != OLD_SKILL:
                raise SystemExit(f'Existing edits: {path}')
            backup = root / '.packages/native-SKILL.md.bak'
            if not backup.exists():
                backup.write_bytes(path.read_bytes())
    for path, content in files.items():
        if not path.exists() or path.read_bytes() != content:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(content)
            print(path)


if __name__ == '__main__':
    install(ROOT)
