# Pinned by digest, not by tag: a re-push of `debian:bookworm-slim` would otherwise
# silently change what this image is built FROM, and the browser/toolchain verified
# here would not be the one that ships. Bump deliberately
# (docs/image-baking.md §3 rule 3).
FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e

# ---- Base + build toolchain + outbound Git client + locales ----
RUN apt-get update -o Acquire::Languages=none && apt-get upgrade -y && \
    apt-get install -y --no-install-recommends \
        wget curl git ca-certificates \
        build-essential \
        python3 python3-pip \
        openssh-client \
        locales bash-completion \
        neofetch \
        tini \
    && apt-get clean && rm -rf /var/lib/apt/lists/*

# ---- UTF-8 locale (avoids warnings in git/node/etc.) ----
RUN sed -i 's/^# *\(en_US.UTF-8\)/\1/' /etc/locale.gen && \
    locale-gen en_US.UTF-8
ENV LANG=en_US.UTF-8 \
    LC_ALL=en_US.UTF-8

# ---- Node.js 24 (NodeSource) ----
SHELL ["/bin/bash", "-o", "pipefail", "-c"]
RUN curl -fsSL https://deb.nodesource.com/setup_24.x | bash - && \
    apt-get install -y nodejs && \
    apt-get clean && rm -rf /var/lib/apt/lists/*

# ---- ttyd: web terminal fallback (optional, own port) ----
COPY agent/runtime/versions.json /opt/environment/agent/runtime/versions.json
RUN python3 -c 'import json; print("\n".join(k+"="+v for k,v in json.load(open("/opt/environment/agent/runtime/versions.json")).items()))' >/opt/pins
RUN source /opt/pins && wget -qO /bin/ttyd "https://github.com/tsl0922/ttyd/releases/download/${ttyd}/ttyd.x86_64" && \
    chmod +x /bin/ttyd

ENV NODE_ENV=development \
    PATH="/usr/local/bin:${PATH}"

# ════════════════════════════════════════════════════════════════════════════════
# BAKED TOOLCHAIN
# ────────────────────────────────────────────────────────────────────────────────
# Everything below used to be installed by platforms/docker/install-tools.sh **on every boot**
# (the root FS is not persisted, so it re-installed the world each start). That made
# every redeploy a fresh chance to come up without a browser or without an agent,
# and every failure was non-fatal by design — so it was quiet.
#
# The failure modes that motivated moving it here are measured, not theoretical:
# a package mirror serving at <1 KB/s, and a distro-built browser that installs and
# then dies at exec time because the base release is older than the one it was
# compiled against. Both are invisible at boot and loud at build.
# Full reasoning, rules and the Railway migration plan: docs/image-baking.md
#
# install-tools.sh is NOT removed: it keeps a guarded fallback for every item below,
# so a running container can still be repaired. On a healthy image it is a no-op.
# ════════════════════════════════════════════════════════════════════════════════

# ---- ONE apt transaction: app toolchain + interactive browser + GitHub CLI ----
# Measured on the cold build (2026-10-29, Railway amd64): these used to be three
# separate layers — 56.4 s (app toolchain) + 4.4 s (gh) + 51.2 s (browser) = 112 s,
# i.e. 66 % of the whole build. Every layer repeated `apt-get update` and its own
# dpkg configure pass. A single stage runs strictly sequentially (each RUN builds on
# the previous layer), so merging them is a real saving, not a style preference.
# Cost, accepted knowingly: a change to any one group now rebuilds all three. All of
# them change rarely, and the browser is pinned.
#
# What is in here and why:
# ffmpeg          : LangGraph runtime (core/langgraph.json) + media pipeline
# lsof            : `./dev` preflight and `./dev stop` (port detection)
# unzip / jq      : tool installers, JSON parsing in shell helpers
# build-essential : source-built Python deps (e.g. forbiddenfruit)
# poppler-utils   : pdftotext for the book-to-skill skill
# fontconfig + fonts-liberation : font rendering for overlay/render workers
# fonts-noto-cjk  : without it every Chinese page renders as tofu, headless included
# gh              : GitHub CLI, from GitHub's own apt source (not in Debian). Auth needs
#                          no login step: it reads GH_TOKEN / GITHUB_TOKEN, which this
#                          container already injects for git HTTPS.
#
# The browser itself is NOT an apt package: it is the Chrome for Testing build that
# playwright installs under PLAYWRIGHT_BROWSERS_PATH, run headless by
# scripts/start-browser.sh. No X server, window manager or VNC is installed — the agent
# drives it over local CDP and shares screenshots in chat (agent/docs/interactive-browser.md).
RUN mkdir -p -m 755 /etc/apt/keyrings \
    && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
         -o /etc/apt/keyrings/githubcli-archive-keyring.gpg \
    && chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
         > /etc/apt/sources.list.d/github-cli.list \
    && apt-get update -o Acquire::Languages=none \
    && apt-get install -y --no-install-recommends \
        ffmpeg lsof unzip jq \
        build-essential \
        poppler-utils \
        fontconfig fonts-liberation \
        fonts-noto-cjk \
        gh \
    && apt-get clean && rm -rf /var/lib/apt/lists/*

# ---- uv + Python 3.12 ----
# The repo requires >=3.12; Debian's system python3 is 3.11.
# UV_PYTHON_INSTALL_DIR is pinned to a fixed path **inside the image** on purpose:
# uv otherwise resolves its data dir from XDG_DATA_HOME, which this container points
# at the /workspace volume — so a boot-time `uv python install` would store the
# interpreter somewhere the image cannot see and the baked one would be invisible.
# `python3.12` on PATH is an absolute symlink, so it survives regardless.
ENV UV_PYTHON_INSTALL_DIR=/usr/local/share/uv/python
RUN curl -LsSf https://astral.sh/uv/install.sh | env UV_INSTALL_DIR=/usr/local/bin sh \
    && uv python install 3.12 \
    && ln -sf "$(uv python find 3.12)" /usr/local/bin/python3.12 \
    && rm -rf /root/.cache/uv

# ---- pnpm (pinned, via corepack) ----
# Keep the pin in sync with platforms/docker/install-tools.sh (fallback path).
RUN source /opt/pins && corepack enable pnpm && corepack prepare "pnpm@$pnpm" --activate

# ---- Doppler CLI (secrets management; token injected at runtime via DOPPLER_TOKEN) ----
RUN curl -fsSL https://cli.doppler.com/install.sh | sh \
    && rm -rf /var/lib/apt/lists/*

# ---- Javascript CLIs: Neon, Railway, OpenChamber ----
# Each installs independently so one upstream failure does not take the others down
# (the boot script keeps the same per-tool fallback).
#   neon         : neonctl — authenticates natively via NEON_API_KEY, no login step
#   @railway/cli : ships a postinstall -> needs --allow-scripts under npm 11
#   openchamber  : the official Web UI, pinned with the OpenCode CLI.
RUN source /opt/pins && npm i -g neon \
    && npm i -g "@openchamber/web@$openchamber" \
    && npm cache clean --force

# Only allow required npm lifecycle scripts.
RUN source /opt/pins && npm i -g \
        --allow-scripts=@railway/cli \
        --allow-scripts=@opencode/cli \
        --allow-scripts=@larksuite/cli \
        "@railway/cli" "@opencode/cli@$opencode" "@colbymchenry/codegraph@$codegraph" "playwright@$playwright" \
        "@larksuite/cli@$lark_cli" \
    && printf '#!/bin/sh\nexec playwright cli "$@"\n' > /usr/local/bin/playwright-cli \
    && chmod +x /usr/local/bin/playwright-cli \
    && npm cache clean --force

# ---- Headless browser: Chrome for Testing, baked in ----
# PLAYWRIGHT_BROWSERS_PATH must be in scope for this RUN *and* for every later RUN and for the
# container, so it is set here as an ENV rather than inline. `playwright install --with-deps`
# runs apt, which needs its lists again after the layer above cleaned them.
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
RUN apt-get update -o Acquire::Languages=none \
    && playwright install --with-deps --no-shell chromium \
    && apt-get clean && rm -rf /var/lib/apt/lists/* \
    && rm -rf /root/.cache/ms-playwright

# ---- book-to-skill PDF extractors ----
# The baked book-to-skill skill runs scripts/extract.py, which needs a PDF text
# extractor: poppler's pdftotext (above) is preferred, pypdf / pdfminer.six are the
# Python fallbacks. Debian's python3 is PEP 668 externally-managed, hence
# --break-system-packages. docling (better tables, for `--mode technical`) is
# deliberately NOT installed: large and slow.
RUN pip3 install --break-system-packages --quiet pypdf pdfminer.six \
    && rm -rf /root/.cache/pip

# ---- Build-time assertions: a broken image must fail HERE, not at boot ----
# Installing successfully is not evidence that a binary runs: the Chromium this
# image was modelled on installed cleanly and then died with a symbol lookup error.
# Keep this list in sync with what the sections above promise.
RUN set -eu; source /opt/pins; \
    fail() { echo "ASSERT FAILED: $*" >&2; exit 1; }; \
    for t in git curl wget jq ffmpeg lsof unzip pdftotext gh uv pnpm doppler \
             neon railway openchamber opencode codegraph python3.12 node npm; do \
      command -v "$t" >/dev/null 2>&1 || fail "$t not on PATH"; \
    done; \
    CHROME_BIN="$(ls -d "${PLAYWRIGHT_BROWSERS_PATH}"/chromium-*/chrome-linux*/chrome 2>/dev/null | head -1)"; \
    [ -n "$CHROME_BIN" ] && [ -x "$CHROME_BIN" ] \
      || fail "Chrome for Testing missing under ${PLAYWRIGHT_BROWSERS_PATH}"; \
    python3.12 -c 'import sys; assert sys.version_info[:2] == (3, 12), sys.version' \
      || fail "python3.12 is not 3.12"; \
    python3 -c 'import pypdf, pdfminer' || fail "pypdf/pdfminer missing"; \
    test "$(pnpm --version)" = "$pnpm" || fail "pnpm version"; \
    node --version | grep -q '^v24\.' || fail "node is not 24.x"; \
    test "$(opencode --version)" = "opencode v$opencode" || fail "opencode version"; \
    test "$(codegraph --version)" = "$codegraph" || fail "codegraph version"; \
    test "$(openchamber --version)" = "$openchamber" || fail "openchamber version"; \
    test "$(playwright --version)" = "Version $playwright" || fail "playwright version"; \
    test -f "$(npm root -g)/@openchamber/web/dist/index.html" || fail "OpenChamber Web UI missing"; \
    echo "browser: headless Chrome for Testing at $CHROME_BIN"; \
    echo "baked toolchain OK"

# ---- Bake non-sensitive opencode config (copied from host global config) ----
# Sensitive credentials (auth.json / account.json / opencode.db) are NOT baked;
# they are injected at runtime via env vars (OPENCODE_* / provider keys).
COPY agent/ /opt/environment/agent/
COPY platforms/ /opt/environment/platforms/
ARG ENVIRONMENT_REVISION=unknown
ENV ENVIRONMENT_REVISION=$ENVIRONMENT_REVISION

# ---- Persistence: redirect opencode, magic-context, and openchamber state to the /workspace volume ----
# OpenChamber default is ~/.config/openchamber (under ephemeral /root) and it does
# NOT follow XDG_CONFIG_HOME, so it needs its own pointer onto the volume.
ENV XDG_DATA_HOME=/workspace/.opencode/data \
    XDG_CONFIG_HOME=/workspace/.opencode/config \
    OPENCHAMBER_DATA_DIR=/workspace/.opencode/config/openchamber

# ---- opencode headless server: basic auth (user opencode, password overridable) ----
ENV OPENCODE_SERVER_USERNAME=opencode

# ---- Working dir on the mounted volume ----
WORKDIR /workspace

# Keep /scripts stable for container tools and existing runbooks.
RUN ln -s /opt/environment/platforms/docker /scripts \
    && ln -s /scripts/entrypoint.sh /entrypoint.sh \
    && install -m 755 /scripts/agent-env /usr/local/bin/agent-env \
    && chmod +x /scripts/*.sh /scripts/pw /scripts/xdg-open \
    && for profile in docker railway fly; do \
         XDG_CONFIG_HOME=/tmp/check-config python3 /opt/environment/agent/runtime/environment.py plan "$profile" >/dev/null || exit 1; \
       done

# Only OpenChamber needs a public HTTP route.
EXPOSE 3001

# ---- tini as PID 1: reap orphaned children so zombies cannot pile up ----
# `entrypoint.sh` ends with `exec tail -f /dev/null`, so without an init the
# keep-alive `tail` *is* PID 1 and never wait()s. Any orphaned descendant whose
# parent exits first (esbuild's service child, codegraph's watchdog, short-lived
# bash/grep) is re-parented to PID 1 and, once it exits, stays a permanent
# zombie. Zombies are counted against the cgroup's pids.max (1000 here) and are
# never released, so after ~2 days every fork() fails with EAGAIN and even `git`
# cannot start — the container appears "stuck" until it is restarted. tini only
# reaps; the keep-alive process and the rest of entrypoint.sh are unchanged.
# `-s` (subreaper) is harmless as PID 1 and also reaps if tini is ever nested
# under another init instead of being PID 1.
ENTRYPOINT ["/usr/bin/tini", "-s", "--"]
CMD ["/usr/local/bin/agent-env", "boot"]
