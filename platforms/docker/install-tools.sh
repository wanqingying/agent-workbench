#!/usr/bin/env bash
# Verify the baked tools and repair missing packages only.
set -euo pipefail
pin() { jq -er ".$1" /opt/environment/agent/runtime/versions.json; }

log() { printf '→ %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }


[ "$(id -u)" -eq 0 ] || die "must run as root (the dev container runs as root)"

# ── 1. System packages (repair only) ────────────────────────────────────────────
# ffmpeg          : required by the LangGraph runtime (core/langgraph.json) + media pipeline
# lsof            : required by `./dev` preflight and `./dev stop` (port detection)
# unzip           : used by a few tool installers
# jq              : JSON parsing in shell helpers
# build-essential : source-built Python deps (e.g. forbiddenfruit) compile against it
# poppler-utils   : pdftotext for the baked book-to-skill skill (PDF text extraction)
# fontconfig + fonts-liberation : font rendering for overlay/render workers
# Baked into the image; this block only runs if one of them is gone.
log "1/5 system packages (apt)"
missing_pkgs=""
for pkg in ffmpeg lsof unzip jq build-essential poppler-utils fontconfig fonts-liberation; do
  dpkg-query -W -f='${Status}' "$pkg" 2>/dev/null | grep -q 'install ok installed' \
    || missing_pkgs="$missing_pkgs $pkg"
done
if [ -z "$missing_pkgs" ]; then
  log "  already in image — skipped"
else
  log "  missing:$missing_pkgs — repairing"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y --no-install-recommends $missing_pkgs >/dev/null
  apt-get clean
  rm -rf /var/lib/apt/lists/*
fi

# ── 2. uv + Python 3.12 ─────────────────────────────────────────────────────────
# uv self-installs to /usr/local/bin (root-FS; reinstalled each boot). Its managed pythons live
# under the uv data dir, which follows $HOME — on this container $HOME sits in the persistent
# /workspace volume, so an already-installed 3.12 survives redeploys and this step is a no-op.
log "2/5 uv"
if ! command -v uv >/dev/null 2>&1; then
  curl -LsSf https://astral.sh/uv/install.sh | env UV_INSTALL_DIR=/usr/local/bin sh
fi

log "3/5 Python 3.12"
# Baked into the image (uv-managed, under /usr/local/share/uv/python). Only rebuild the
# symlink if it is gone; the interpreter itself is already there.
if command -v python3.12 >/dev/null 2>&1; then
  log "  already in image — skipped"
else
  uv python install 3.12   # idempotent: skips if already managed
  # Expose the uv-managed interpreter on PATH as python3.12 (uv's managed pythons are NOT on PATH
  # by default). uv's data dir follows XDG_DATA_HOME, which points at the volume, so this is the
  # repair path for a container whose baked symlink was lost.
  ln -sf "$(uv python find 3.12)" /usr/local/bin/python3.12
fi

# ── 3. pnpm (pinned, via corepack) ──────────────────────────────────────────────
# Baked into the image. corepack shims live in the node bin dir; re-enabling is
# cheap and offline once the version is prepared, but skip it when pnpm resolves.
log "4/5 pnpm"
if command -v pnpm >/dev/null 2>&1; then
  log "  already in image — skipped"
else
  corepack enable pnpm
  corepack prepare "pnpm@$(pin pnpm)" --activate
fi

# ── 4. Doppler CLI ──────────────────────────────────────────────────────────────
log "5/5 Doppler CLI"
if ! command -v doppler >/dev/null 2>&1; then
  curl -fsSL https://cli.doppler.com/install.sh | sh
fi

# ── Doppler auto-auth via DOPPLER_TOKEN ─────────────────────────────────────────
# Headless containers can't run `doppler login` (browser). If DOPPLER_TOKEN is set
# (Service Token dp.st.* or personal dp.pt.*), configure it so `doppler run` etc.
# work without further interaction. Skip silently if unset (user logs in later).
if [ -n "${DOPPLER_TOKEN:-}" ]; then
  log "configuring doppler token from DOPPLER_TOKEN"
  echo "$DOPPLER_TOKEN" | doppler configure set token --scope / >/dev/null
fi

# ── 5. Neon CLI ─────────────────────────────────────────────────────────────────
# neonctl (alias `neon`) — Serverless Postgres project/branch/db management.
# The CLI authenticates natively via the NEON_API_KEY env var (no configure step
# needed, unlike doppler): credential order is --api-key > NEON_API_KEY >
# credentials.json (from `neon auth`) > interactive web.
log "Neon CLI"
if ! command -v neon >/dev/null 2>&1; then
  npm install -g neon >/dev/null \
    || log "warning: neon CLI install failed (continuing)"
fi
if [ -n "${NEON_API_KEY:-}" ]; then
  log "neon: NEON_API_KEY present (used natively by the CLI, no login needed)"
fi

# ── Railway CLI ───────────────────────────────────────────────────────────────
# @railway/cli ships a postinstall script, so npm 11 (allow-scripts) needs the
# --allow-scripts flag. Installed per boot because /usr/local (npm global) is
# wiped on redeploy. Auth is via `railway login --browserless` or RAILWAY_API_TOKEN.
log "Railway CLI"
if ! command -v railway >/dev/null 2>&1; then
  npm install -g --allow-scripts=@railway/cli @railway/cli >/dev/null \
    || log "warning: Railway CLI install failed (continuing)"
fi

# ── OpenChamber (web UI for OpenCode) + OpenCode v2 ───────────────────────────
# Use the same official npm packages and pins as the Dockerfile. This is only a
# repair path for missing binaries; it does not replace the baked versions.
# OpenChamber owns the managed OpenCode server (see entrypoint.sh).
# Install failure is non-fatal so other services can still start;
# the web UI is just skipped (entrypoint.sh already guards on `command -v openchamber`).
OPENCHAMBER_VERSION="$(pin openchamber)"
log "OpenChamber ${OPENCHAMBER_VERSION} (upstream npm)"
if ! command -v openchamber >/dev/null 2>&1; then
  npm install -g "@openchamber/web@${OPENCHAMBER_VERSION}" >/dev/null \
    || log "warning: OpenChamber install failed (continuing without web UI)"
fi

# ── OpenCode v2 CLI ───────────────────────────────────────────────────────────
# Official npm method (https://opencode.ai/v2/docs): `npm install -g @opencode/cli`.
# OpenChamber 2.x drives OpenCode 2.x and will not use v1: with `opencode-ai`
# installed it reports "Configured OpenCode binary not found" and runs without an
# agent. `@opencode/cli` installs the v2 `opencode` binary that OpenChamber finds
# on PATH. npm 11 needs --allow-scripts here too (same flag as @railway/cli
# below). Note the flag does NOT gate the binary: measured on npm 11.19.1, the
# platform payload rides along as an optionalDependency that npm itself
# hard-links into bin/, so `opencode` works with or without the flag. Passing it
# just silences the install-scripts warning and lets the package's own
# postinstall (binary resolution / AVX2 selection) run.
# The Dockerfile bakes this package too, so the guard below normally skips the
# install; this is the fallback when the baked copy is missing. Keep the pin in
# sync with the Dockerfile line. Installed per boot because
# /usr/local (npm global) is wiped on redeploy.
OPENCODE_VERSION="$(pin opencode)"
log "OpenCode CLI (v2) ${OPENCODE_VERSION}"
if ! command -v opencode >/dev/null 2>&1; then
  npm install -g --allow-scripts=@opencode/cli "@opencode/cli@${OPENCODE_VERSION}" >/dev/null \
    || log "warning: opencode CLI install failed (continuing without AI agent)"
fi

# Log what is actually on PATH (the baked Dockerfile install wins for opencode,
# so this is the line that says which pair this boot is really running).
log "resolved: openchamber $(openchamber --version 2>/dev/null || echo 'n/a') · opencode $(opencode --version 2>/dev/null || echo 'n/a')"

if ! command -v codegraph >/dev/null; then
  npm install -g "@colbymchenry/codegraph@$(pin codegraph)"
fi

# ── lark-cli (Feishu/Lark) ──────────────────────────────────────────────────────
# Repair path only: the image bakes it (Dockerfile). The npm package
# is a launcher whose postinstall fetches the Go binary from GitHub Releases, so it needs
# --allow-scripts; that download is also why a failed fetch must be non-fatal here.
# Credentials live in ~/.lark-cli + ~/.local/share/lark-cli, symlinked to the volume by
# entrypoint.sh — reinstalling the CLI never touches them.
LARK_CLI_VERSION="$(pin lark_cli)"
if command -v lark-cli >/dev/null 2>&1; then
  log "resolved: lark-cli $(lark-cli --version 2>/dev/null | awk '{print $NF}' || echo 'n/a') (pin ${LARK_CLI_VERSION})"
else
  log "lark-cli ${LARK_CLI_VERSION} (baked copy missing; reinstalling)"
  npm install -g --allow-scripts=@larksuite/cli "@larksuite/cli@${LARK_CLI_VERSION}" >/dev/null 2>&1 \
    || log "warning: lark-cli install failed (continuing)"
fi

# ── Headless browser (Chrome for Testing, installed by playwright) ──────────────
# No X server, window manager or VNC: scripts/start-browser.sh runs Chrome in headless mode and
# the agent drives it over CDP. The browser is baked into the image at PLAYWRIGHT_BROWSERS_PATH;
# this repair path only re-fetches it when that copy is gone. Enabled unless BROWSER_ENABLE=0.
# Runbook: docs/interactive-browser.md
if [ "${BROWSER_ENABLE:-1}" != 0 ]; then
  export PLAYWRIGHT_BROWSERS_PATH="${PLAYWRIGHT_BROWSERS_PATH:-/opt/ms-playwright}"
  if ls -d "$PLAYWRIGHT_BROWSERS_PATH"/chromium-*/chrome-linux*/chrome >/dev/null 2>&1; then
    log "headless browser: already present"
  else
    log "headless browser: installing Chrome for Testing into $PLAYWRIGHT_BROWSERS_PATH"
    apt-get update -qq
    playwright install --with-deps --no-shell chromium >/dev/null 2>&1 \
      || log "warning: Chrome for Testing install failed (continuing)"
    apt-get clean
    rm -rf /var/lib/apt/lists/*
  fi
fi

# ── GitHub CLI (gh) ─────────────────────────────────────────────────────────────
# gh is not in the Debian repos, so add GitHub's official apt source (keyring +
# list under /etc/apt, both ephemeral and re-created on each boot) and install it.
# Installed per boot because /usr is rebuilt on redeploy; guarded so a re-run is a
# no-op. Auth needs no login step: gh reads the GH_TOKEN / GITHUB_TOKEN env var
# (the same GITHUB_TOKEN this container already injects for git HTTPS).
log "GitHub CLI (gh)"
if ! command -v gh >/dev/null 2>&1; then
  mkdir -p -m 755 /etc/apt/keyrings
  curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
    -o /etc/apt/keyrings/githubcli-archive-keyring.gpg
  chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
    > /etc/apt/sources.list.d/github-cli.list
  apt-get update -qq
  apt-get install -y --no-install-recommends gh >/dev/null \
    || log "warning: gh install failed (continuing)"
  apt-get clean
  rm -rf /var/lib/apt/lists/*
fi

# ── book-to-skill PDF extractors ─────────────────────────────────────────────────
# The baked book-to-skill skill (agent/opencode/skills/book-to-skill) runs
# scripts/extract.py, which needs a PDF text extractor. poppler's pdftotext (apt, step 1)
# is fastest and preferred; pypdf / pdfminer.six are Python fallbacks. Python packages
# install into the root FS (wiped on redeploy) -> reinstall per boot. Debian's python3 is
# PEP 668 externally-managed, hence --break-system-packages. docling (better tables/code
# for `--mode technical`) is deliberately NOT installed: it is large and slow to install.
log "book-to-skill PDF extractors"
if ! python3 -c 'import pypdf, pdfminer' >/dev/null 2>&1; then
  pip3 install --break-system-packages --quiet pypdf pdfminer.six
fi

# ── smoke test ────────────────────────────────────────────────────────────────────
log "verifying toolchain"
for tool in uv python3.12 pnpm doppler pdftotext; do
  command -v "$tool" >/dev/null 2>&1 || die "$tool missing after install"
done
for tool in gh neon railway openchamber; do
  command -v "$tool" >/dev/null 2>&1 || log "warning: $tool missing (optional)"
done
command -v opencode >/dev/null 2>&1 || log "warning: opencode CLI missing (optional; OpenChamber needs it for its agent)"
printf 'uv        %s\n' "$(uv --version)"
printf 'pnpm      %s\n' "$(pnpm --version)"
printf 'doppler   %s\n' "$(doppler --version)"
printf 'neon      %s\n' "$(neon --version 2>/dev/null || echo installed)"
printf 'railway   %s\n' "$(railway --version 2>/dev/null || echo installed)"
printf 'gh        %s\n' "$(gh --version 2>/dev/null | head -1 || echo missing)"
printf 'openchamber %s\n' "$(openchamber --version 2>/dev/null || echo installed)"
printf 'opencode   %s\n' "$(opencode --version 2>/dev/null | head -1 || echo missing)"
printf 'ffmpeg    %s\n' "$(ffmpeg -version 2>/dev/null | head -1)"
printf 'lsof      %s\n' "$(lsof -v 2>&1 | grep -oE 'revision: [0-9.]+' | head -1)"
printf 'pdftotext %s\n' "$(pdftotext -v 2>&1 | head -1)"
printf 'pypdf     %s\n' "$(python3 -c 'import pypdf; print(getattr(pypdf, "__version__", "installed"))' 2>/dev/null || echo missing)"
printf 'chrome    %s\n' "$(ls -d "${PLAYWRIGHT_BROWSERS_PATH:-/opt/ms-playwright}"/chromium-*/chrome-linux*/chrome 2>/dev/null | head -1 || echo missing)"
