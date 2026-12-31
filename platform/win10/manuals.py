"""Adapt only the staged copy; missing anchors stop setup before live writes."""
from pathlib import Path
import sys
import shutil

root, repo = map(Path, sys.argv[1:])
platform = Path(__file__).parent


def read(name):
    return (root / name).read_text(encoding="utf-8")


def write(name, text):
    (root / name).write_text(text, encoding="utf-8")


def section(text, start, end, replacement):
    first = text.index(start)
    return text[:first] + replacement + "\n\n" + text[text.index(end, first + len(start)):]


name = "commands/ctx-clean.md"
write(name, section(read(name), "2. 标记完成后", "注意：",
                    r'2. 标记完成后运行 `python "$env:USERPROFILE\.config\opencode\bin\ctx-flush"`，让清理在下一轮生效。'))
name = "skills/opencode-db/SKILL.md"
write(name, section(read(name), "   ```bash", "4. Check",
                    r'''   ```powershell
   $script = "$HOME\.config\opencode\skills\opencode-db\scripts\query.mjs"
   node "$script" query 'SELECT directory,COUNT(*) AS sessions FROM session_v2 WHERE time_archived IS NULL GROUP BY directory ORDER BY sessions DESC LIMIT 10'
   ```'''))
name = "skills/opencode-db/references/queries.md"
write(name, read(name).replace("'/tmp/%'", "'%/AppData/Local/Temp/%'"))
name = "skills/model-fingerprint/SKILL.md"
write(name, read(name).replace("sh scripts/fp.sh", r"pwsh -NoProfile -File scripts\fp.ps1")
      .replace("$XDG_DATA_HOME/model-fingerprint", r"$HOME\.local\share\model-fingerprint"))
shutil.copyfile(platform / "fp.ps1", root / "skills/model-fingerprint/scripts/fp.ps1")
for name in ("skills/deep-research/SKILL.md", "skills/deep-research/references/source-routing.md",
             "skills/deep-research/scripts/browse.mjs"):
    write(name, read(name).replace("VNC browser", "local Chrome window"))
name = "skills/lark-doc/references/lark-doc-md.md"
write(name, section(read(name), "- **双引号", "## 图片语法",
                    "PowerShell 多行内容优先用 UTF-8 文件和 `--content '@./_content.md'`，或用单引号 here-string 传入标准输入。"))
name = "skills/skill-creator/SKILL.md"
write(name, read(name).replace("open /tmp/eval_review_<skill-name>.html", r'Start-Process "$env:TEMP\eval_review_<skill-name>.html"')
      .replace("/tmp/", "$env:TEMP/"))
name = "skills/book-to-skill/SKILL.md"
text = section(read(name), "## Container adaptation", "## Modes of Operation",
               r"## Windows OpenCode" + "\n\n" + r"Use `$HOME\.config\opencode\skills\book-to-skill` for the converter and `python -m pip` for dependencies.")
text = section(text, "## Skill Locations", "## Step 0", r'Set `$SKILLS_HOME = "$HOME\.config\opencode\skills"` for global skills. Use `.opencode\skills` only for explicit project scope.')
text = section(text, '```bash\nSCRIPT_PATH=', "Before extraction", r'''```powershell
$SCRIPT_PATH = "$HOME\.config\opencode\skills\book-to-skill\scripts\extract.py"
python "$SCRIPT_PATH" @INPUT_PATHS --mode $BOOK_TYPE --install-missing ask
```''')
text = section(text, "```bash\n# Size check", "\n```", r'''```powershell
Get-Content $FULL_TEXT_PATH | Measure-Object -Word
Select-String -LiteralPath $FULL_TEXT_PATH -Pattern '^\s*Chapter\s+\d+' | Select-Object -First 40
Get-Content $FULL_TEXT_PATH | Select-Object -Skip ($start-1) -First ($end-$start+1)''')
text = section(text, "Choose the destination skill root", "If the skill already exists", "Use the OpenCode root chosen above. Check for an existing skill before writing.")
text = section(text, 'SKILL_CONVERTER_ROOT="$(cd', '\n```', '$SKILL_CONVERTER_ROOT = Split-Path (Split-Path $SCRIPT_PATH)\npython "$SKILL_CONVERTER_ROOT/tools/scan_generated_skill.py" "$SKILLS_HOME/<skill_name>"')
text = section(text, "## Step 10", "## Step 11",
               "## Step 10 — Cleanup and report\n\nVerify the generated SKILL.md, scan results and actual discovery. Clean only this run's temporary workdir after confirming the metadata path. Report the destination, chapters, coverage, limitations and example usage.")
write(name, text.replace('"$PYTHON_BIN"', 'python').replace('mkdir -p', 'New-Item -ItemType Directory -Force').replace("```bash", "```powershell"))

browser = (platform / "browser.md").read_text(encoding="utf-8")
write("skills/playwright-cli/SKILL.md", "---\nname: playwright-cli\ndescription: Automate browser interactions, test web pages and work with Playwright tests.\n---\n\n" + browser)
for doc in ("browser-self-check", "interactive-browser", "agent-web-access", "reddit-data-access"):
    write(f"docs/{doc}.md", browser + f"\n历史容器调研及站点说明见 `{repo / 'docs' / (doc + '.md')}`。\n")
write("docs/worktrees.md", "# Windows worktrees\n\n在主检出执行 `git worktree list`。新目录遵循本机 opencode.jsonc 的 `worktree.directory`。只在用户明确要求时新建，任务名由用户维护。\n")
for doc in ("win10-setup", "win10-restart"):
    shutil.copyfile(repo / "docs" / (doc + ".md"), root / "docs" / (doc + ".md"))
write("docs/internals.md", f"# 本机运行架构\n\n详见 [安装](win10-setup.md) 和 [启动](win10-restart.md)。Railway 容器历史见 `{repo / 'docs/internals.md'}`。\n")
name = "docs/lark-cli.md"
text = read(name)
write(name, "# 飞书 CLI（Windows）\n\n首次配置运行 `lark-cli config init --new`，由用户完成授权。用 `lark-cli auth status` 核实身份。\n\n"
      + text[text.index("## 常用命令"):text.index("## 凭证：")])
name = "docs/ai-model-pricing.md"
write(name, read(name).replace("python3 ", "python ").replace("/tmp/opencode", r"$env:TEMP\opencode"))
