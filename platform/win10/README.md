# platform/win10 — Windows 10 overlay

This directory holds everything that exists **only** for running the agent stack on a
native Windows 10 machine. `main` stays the Linux/Railway container; this branch
(`win10-compat`) is `main` + this overlay.

## Why an overlay instead of a fork

The two environments share almost everything: `opencode.jsonc`, `magic-context.jsonc`,
the skills, the machine-level docs, the local plugins, the BD version pins. Key differences:

| Difference | Where it lives here |
|---|---|
| No KasmVNC / ttyd / tini | documented in `docs/win10-setup.md`; nothing to install |
| No `wt` wrapper (worktrees are plain `git worktree` on `E:`) | `AGENTS.win10.md` |
| Global agent rules without container-only commands | `AGENTS.win10.md` (installed as the global `AGENTS.md`) |
| `worktree.directory` must not be `/workspace/worktrees` | `setup.ps1` rewrites that one value in the copied `opencode.jsonc` |
| Bootstrap is PowerShell, not `entrypoint.sh` | `setup.ps1` / `verify.ps1` |

CodeGraph runs the bundled Windows CLI on demand. The Linux vault socket and the
Railway-generated memory-service instruction are excluded. Retired discovery entries
are moved to `%USERPROFILE%\.config\retired-bd010`.

## Sync procedure

```bash
git fetch origin main
git merge origin/main
```

The merge surface is deliberately tiny:

- **New files only** under `platform/win10/` → never conflicts, `main` never touches them.
- Check the Windows branches in `lib/session-search.ts`, `plugins/codegraph/index.ts`
  and the RPC discovery logic in `bin/ctx-flush` when merging upstream changes.
- **`AGENTS.win10.md` must be re-synced by hand** whenever `opencode-config/opencode/AGENTS.md`
  changes on `main`. `verify.ps1` reports any *shared* heading that went missing, so a new rule
  section cannot be skipped silently. The environment-specific headings are excluded on
  purpose, since they describe different machines.
- **BD pins** in `versions.psd1` — the same commit that bumps
  `versions/BD-INDEX.md` must bump them, or the laptop runs a different stack.

Rule of thumb: if a change benefits both environments, land it on `main` first and merge
down. Only genuinely Windows-only work goes on this branch.

## Files

| File | Purpose |
|---|---|
| `setup.ps1` | Install pinned tools, validate staged output, then sync. `-CheckOnly` reports drift without changing the installation. |
| `render.ps1`, `manuals.py` | Generate Windows configuration, launcher and skill instructions in a temporary directory |
| `sync.ps1` | Archive retired paths, replace changed files individually, publish opencode.jsonc last |
| `start.ps1` | One-shot start after a reboot: keys from `.env`, OpenChamber on 3000, debug Chrome on 9222, waits for `/health` |
| `verify.ps1` | Read-only health check: prints PASS/FAIL per signal and exits non-zero on failure |
| `AGENTS.win10.md` | Global agent instructions for Windows (installed as `~/.config/opencode/AGENTS.md`) |
| `../../docs/win10-setup.md` | Human runbook: what to install, in what order, and why |
| `../../docs/win10-restart.md` | Reboot runbook: start/verify the local stack, logs, autostart, troubleshooting |

## Version pins

The Windows machine runs the **same BD** as the container (see `versions/BD-INDEX.md`);
`setup.ps1` and `verify.ps1` read `versions.psd1`, currently from `BD-010`:

| Package | Version |
|---|---|
| `@opencode/cli` | 2.6.7 |
| `@openchamber/web` | 2.12.1 (official npm) |
| `@colbymchenry/codegraph` | 1.6.7 |
| `playwright` | 1.66.1 |
| `@larksuite/cli` | 1.0.99 |

`magic-context` is not an npm global: it is the plugin spec inside `opencode.jsonc`
(`0.49.161`), so it follows the config copy.
