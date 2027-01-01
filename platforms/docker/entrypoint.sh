#!/bin/bash
set -e

if [ -n "${FLY_APP_NAME:-}" ]; then
    # Do not pass notification credentials down to the UI, agents or shell tools.
    export -n FLY_ALERT_APP_ID FLY_ALERT_APP_SECRET FLY_ALERT_OPEN_ID
    : "${OPENCHAMBER_UI_PASSWORD:?Set the Fly UI password before starting}"
    if [ "${#OPENCODE_SERVER_PASSWORD}" -lt 24 ]; then
        echo "Set a separate random OpenCode password in Fly secrets" >&2
        exit 1
    fi
fi

# ---- Workspace volume: /workspace is mounted by Railway. Keep opencode state here ----
mkdir -p /workspace
cd /workspace

# ---- Ensure the persistent state/config dirs exist on the volume ----
mkdir -p "$XDG_DATA_HOME" "$XDG_CONFIG_HOME"

# ---- OpenChamber data: pin to the volume ----
# OpenChamber keeps settings, projects, themes, and managed chats under
# ~/.config/openchamber by default (ephemeral /root) and does not follow
# XDG_CONFIG_HOME, so point it onto the volume explicitly.
export OPENCHAMBER_DATA_DIR="${OPENCHAMBER_DATA_DIR:-$XDG_CONFIG_HOME/openchamber}"
mkdir -p "$OPENCHAMBER_DATA_DIR"

# ---- Worktrees: pin to the volume ----
# A worktree is a session's working directory, so it has to outlive a redeploy.
# The root filesystem (/tmp, /root, /var/tmp) is rebuilt from the image on every
# start: a worktree created there disappears and the session pointing at it then
# fails with "Directory not found" and cannot be resumed. `worktree.directory`
# in opencode.jsonc sends OpenChamber's own "New worktree" here as well, and
# `wt` (scripts/worktree.sh) is the only sanctioned way for an agent to make one.
export WORKTREE_ROOT="${WORKTREE_ROOT:-/workspace/worktrees}"
mkdir -p "$WORKTREE_ROOT"
ln -sfn /scripts/worktree.sh /usr/local/bin/wt

# `pw` (scripts/pw) — Playwright CLI pinned onto the container's headless Chrome:
# it attaches over CDP (idempotently) instead of launching its own browser, so every
# call lands on the SAME signed-in profile. `playwright cli open` is avoided on purpose:
# it honours ~/.playwright/cli.config.json's cdpEndpoint but navigates the current tab
# away (measured 2026-10-29 on playwright 1.64.1).
if [ -f /scripts/pw ]; then
    chmod +x /scripts/pw 2>/dev/null || true
    ln -sfn /scripts/pw /usr/local/bin/pw
fi

# `xdg-open` — route "the CLI wants to open a browser" (railway login, gh auth login --web)
# to the container's headless Chrome via CDP instead of a no-op. Debian's xdg-open would try
# x-www-browser and never reach that browser; /usr/local/bin wins on PATH.
if [ -f /scripts/xdg-open ]; then
    chmod +x /scripts/xdg-open 2>/dev/null || true
    ln -sfn /scripts/xdg-open /usr/local/bin/xdg-open
fi

# A few auxiliary writers (managed-process registry, telemetry install id in
# package-manager.js) resolve ~/.config/openchamber directly and ignore
# OPENCHAMBER_DATA_DIR. Point the default path at the same volume directory so
# those files persist too and every writer agrees on one root. A real directory
# left by an earlier run in this same container is folded in first (no-clobber,
# the volume wins) so `ln` cannot nest the link inside it.
mkdir -p "$HOME/.config"
if [ -e "$HOME/.config/openchamber" ] && [ ! -L "$HOME/.config/openchamber" ]; then
    cp -an "$HOME/.config/openchamber/." "$OPENCHAMBER_DATA_DIR/"
    rm -rf "$HOME/.config/openchamber"
fi
ln -sfn "$OPENCHAMBER_DATA_DIR" "$HOME/.config/openchamber"

# The Railway CLI keeps its OAuth login in ~/.railway, and /root is rebuilt on
# every redeploy -- so `railway login` had to be repeated after each restart
# (measured 2026-12-04: `railway up` worked, the next boot answered
# "Unauthorized"). Put the directory on the volume instead. A real directory
# left by the image or an earlier run is folded in first (no-clobber, the
# volume wins) so `ln` cannot nest the link inside it.
RAILWAY_HOME="$XDG_CONFIG_HOME/railway"
mkdir -p "$RAILWAY_HOME"
if [ -e "$HOME/.railway" ] && [ ! -L "$HOME/.railway" ]; then
    cp -an "$HOME/.railway/." "$RAILWAY_HOME/"
    rm -rf "$HOME/.railway"
fi
ln -sfn "$RAILWAY_HOME" "$HOME/.railway"

# lark-cli (Feishu/Lark) keeps its app credentials, DPoP key and user tokens in
# two hardcoded paths under $HOME — ~/.lark-cli (config.json) and
# ~/.local/share/lark-cli (credentials + update state). It honours neither
# XDG_CONFIG_HOME nor XDG_DATA_HOME, and $HOME is ephemeral, so an authorization
# completed by hand (QR scan) would be lost on every redeploy. Point both at the
# volume; a real directory left behind in this container is folded in first
# (no-clobber, the volume wins) so `ln` cannot nest the link inside it.
LARK_CLI_DATA_DIR="${LARK_CLI_DATA_DIR:-$XDG_DATA_HOME/lark-cli}"
mkdir -p "$LARK_CLI_DATA_DIR/config" "$LARK_CLI_DATA_DIR/data" "$HOME/.local/share"
for pair in "$HOME/.lark-cli:$LARK_CLI_DATA_DIR/config" "$HOME/.local/share/lark-cli:$LARK_CLI_DATA_DIR/data"; do
    src="${pair%%:*}" dst="${pair#*:}"
    if [ -e "$src" ] && [ ! -L "$src" ]; then
        cp -an "$src/." "$dst/"
        rm -rf "$src"
    fi
    ln -sfn "$dst" "$src"
done

# Initialize only an empty volume. Existing installations require explicit apply.
if [ -n "${FLY_APP_NAME:-}" ]; then
    profile=fly
elif [ -n "${RAILWAY_PROJECT_ID:-}" ]; then
    profile=railway
else
    profile=docker
fi
python3 /opt/environment/agent/runtime/environment.py init "$profile"

# ---- Migrate a v1 OpenCode session database to the v2 schema ----
# OpenCode 2 uses a different schema (session_message/session_inbox) than v1
# (message/part). A v1 database left on this volume from an earlier deploy is
# still readable by the v2 core, but magic-context checks the tables and refuses
# with "expected v2, found v1" — which silently interrupts every turn (the UI
# only says "OpenCode interrupted this reply"). Both the core and the plugin
# hardcode the filename `opencode.db` and the plugin ignores OPENCODE_DB, so the
# only fix is to move the v1 file aside and let v2 recreate it.
# Idempotent: only acts when the file exists and actually has the v1 tables.
OPENCODE_DB_FILE="${XDG_DATA_HOME:-$HOME/.local/share}/opencode/opencode.db"
if [ -f "$OPENCODE_DB_FILE" ]; then
    # Classify by table name; the query avoids string literals so it survives
    # being embedded in this script.
    DB_GEN="$(DBPATH="$OPENCODE_DB_FILE" node -e '
        try {
            const { DatabaseSync } = require("node:sqlite");
            const db = new DatabaseSync(process.env.DBPATH, { readOnly: true });
            const names = db.prepare("SELECT name FROM sqlite_master").all().map((r) => r.name);
            db.close();
            const t = new Set(names);
            if (t.has("message") && t.has("part")) console.log("v1");
            else if (t.has("session_message")) console.log("v2");
            else console.log("unknown");
        } catch { console.log("unknown"); }
    ' 2>/dev/null || echo unknown)"
    if [ "$DB_GEN" = "v1" ]; then
        BACKUP="$OPENCODE_DB_FILE.v1-backup-$(date +%Y%m%d-%H%M%S)"
        # Move all three files: the WAL may hold data not yet checkpointed.
        mv -f "$OPENCODE_DB_FILE" "$BACKUP"
        [ -f "$OPENCODE_DB_FILE-shm" ] && mv -f "$OPENCODE_DB_FILE-shm" "$BACKUP-shm"
        [ -f "$OPENCODE_DB_FILE-wal" ] && mv -f "$OPENCODE_DB_FILE-wal" "$BACKUP-wal"
        echo "migrated v1 opencode.db -> $(basename "$BACKUP") (v2 schema is recreated on first use)"
        # Keep only the newest backup so the volume does not accumulate copies.
        # $BACKUP was just created, so it IS the newest: drop every other main
        # backup (and its -shm/-wal siblings). Iterate the glob directly instead
        # of `ls -t | tail -n +2` — that idiom matches the -shm/-wal siblings too,
        # so `rm -f "$old" "$old-shm" "$old-wal"` could delete the main file it
        # was meant to keep. The glob is expanded before the loop mutates the dir.
        for old in "$OPENCODE_DB_FILE".v1-backup-*; do
            case "$old" in *-shm|*-wal) continue ;; esac
            [ -e "$old" ] || continue
            [ "$old" = "$BACKUP" ] && continue
            rm -f "$old" "$old-shm" "$old-wal"
        done
    fi
fi

# ---- Git identity: configured into the persistent volume's XDG git config ----

# git reads $XDG_CONFIG_HOME/git/config (XDG spec) before ~/.gitconfig; the file
# lives on the /workspace volume so identity survives restarts.
if [ -n "${GIT_USER_NAME:-}" ] || [ -n "${GIT_USER_EMAIL:-}" ]; then
    mkdir -p "$XDG_CONFIG_HOME/git"
    GIT_CONFIG_GLOBAL="$XDG_CONFIG_HOME/git/config" \
        git config --global user.name "${GIT_USER_NAME}"
    GIT_CONFIG_GLOBAL="$XDG_CONFIG_HOME/git/config" \
        git config --global user.email "${GIT_USER_EMAIL}"
fi

# ---- GitHub auth: PAT from GITHUB_TOKEN, stored for HTTPS clone/push ----
# GitHub accepts any username with the PAT as password; 'oauth2' is the most
# generic. The credential file and helper config live in the persistent
# volume, so git operations authenticate without interaction.
if [ -n "${GITHUB_TOKEN:-}" ]; then
    GITHUB_HOST="${GITHUB_HOST:-github.com}"
    mkdir -p "$XDG_CONFIG_HOME/git"
    CRED_FILE="$XDG_CONFIG_HOME/git/credentials"
    OLD_UMASK="$(umask)"
    umask 077
    echo "https://oauth2:${GITHUB_TOKEN}@${GITHUB_HOST}" > "$CRED_FILE"
    umask "$OLD_UMASK"
    chmod 600 "$CRED_FILE"
    GIT_CONFIG_GLOBAL="$XDG_CONFIG_HOME/git/config" \
        git config --global credential.helper "store --file=$CRED_FILE"
fi

# ---- ttyd: optional web-terminal fallback on its own port ----
if [ -n "$TTYD_PORT" ]; then
    /bin/ttyd -p "$TTYD_PORT" -c "${USERNAME:-root}:${PASSWORD}" /bin/bash &
fi

# ---- App-environment bootstrap: idempotent dev-toolchain install (ffmpeg/uv/pnpm/doppler) ----
# Fly starts from the smoke-tested image on each wake. Keep repair available
# for missing binaries and explicit upgrades, without repeating version probes.
fly_tools_ready() {
    local tool
    for tool in openchamber opencode node python3 uv pnpm codegraph; do
        command -v "$tool" >/dev/null || return 1
    done
}
if [ -n "${FLY_APP_NAME:-}" ] &&
    fly_tools_ready &&
    [ -x /usr/bin/opencode ]; then
    echo "[fly] using image toolchain"
elif [ -x /scripts/install-tools.sh ]; then
    /scripts/install-tools.sh
fi

# ---- OpenChamber: web UI that spawns/manages its own OpenCode server ----
# OpenChamber 2.x drives OpenCode 2.x. It starts the embedded `opencode serve`
# itself (on $OPENCODE_PORT, bound to $OPENCHAMBER_OPENCODE_HOSTNAME, default
# 127.0.0.1), so opencode is not started separately here. It reads the standard
# OPENCODE_SERVER_* envs for that server's basic auth.
#
# Launched as a daemon (openchamber's default), NOT `--foreground`. The in-app
# "update available" button installs the new package and restarts the server
# itself, but only for a daemon instance: a foreground instance is assumed to be
# managed by systemd and the updater answers "Foreground servers must be updated
# by their service manager. Set OPENCHAMBER_SYSTEMD_UNIT ...". Neither systemd
# nor the updater's container branch is available here — Railway runs neither
# systemd nor a Docker-detected sandbox (no /.dockerenv, no CONTAINER env).
# Daemon mode writes its own log to
# $OPENCHAMBER_DATA_DIR/logs/openchamber-<port>.log (`openchamber logs`); the
# redirect below only captures the startup banner.
#
# OpenCode 2 config compatibility: the baked opencode.jsonc uses the v2 shape
# (`providers`/`permissions`/`plugins`/`update`/`mcp.servers`); v2 also still
# accepts the v1 shape (`provider` with `npm`/`options`/`id`, `plugin`,
# `permission`, `autoupdate`, `mcp.<name>`). Either way the file must stay free
# of retired v1 keys (model `release_date`/`reasoning`/`attachment`, top-level
# `server`, `compaction.prune`) because v2 re-diagnoses each one on every config
# resolution, which otherwise floods the log and burns CPU. Two v1-only
# behaviors do NOT carry over and are handled here:
#   * v2 reads project instructions from AGENTS.md only — CLAUDE.md is ignored.
#   * v2 renamed the session database schema; a v1 `opencode.db` left on the
#     volume makes magic-context refuse with "expected v2, found v1" and every
#     turn fails silently. Migrate it once (same logic as the dev container).
OPENCHAMBER_PORT="${OPENCHAMBER_PORT:-3001}"
if command -v openchamber >/dev/null 2>&1; then
    # openchamber reads OPENCODE_PORT to decide where its managed opencode
    # server listens; without it the port is allocated dynamically, so pin it
    # here to keep the documented default (4096) stable across restarts.
    export OPENCODE_PORT="${OPENCODE_PORT:-4096}"
    # OpenChamber can rebuild PATH from a login shell. Prefer the binary this
    # image installed, unless the operator explicitly selects a different one.
    if [ -x /usr/bin/opencode ] && [ "${OPENCODE_BINARY:-/usr/bin/opencode}" = /usr/bin/opencode ]; then
        # Keep the service manager on the native binary. PATH clients share
        # this server instead of spawning a second `serve --service` process.
        export OPENCODE_BINARY=/usr/bin/opencode
        install -m 0755 /scripts/opencode-client /usr/local/bin/opencode
    elif [ -z "${OPENCODE_BINARY:-}" ] && command -v opencode >/dev/null 2>&1; then
        export OPENCODE_BINARY="$(command -v opencode)"
    fi
    # Railway terminates TLS at its edge proxy and forwards plain HTTP to the
    # container from 100.64.0.0/10, adding X-Forwarded-Proto: https. Without a
    # trusted proxy OpenChamber's isSecureOrLocalConnection() says false and its
    # openchamber_secret cards render a locked, untypable input. Trust that
    # range by default (still requires X-Forwarded-Proto: https); override with
    # OPENCHAMBER_TRUSTED_PROXIES if the proxy topology changes.
    export OPENCHAMBER_TRUSTED_PROXIES="${OPENCHAMBER_TRUSTED_PROXIES:-100.64.0.0/10}"
    OC_UI_PASSWORD="${OPENCHAMBER_UI_PASSWORD:-${OPENCODE_SERVER_PASSWORD:-}}"
    OC_ARGS=(serve --port "$OPENCHAMBER_PORT" --host 0.0.0.0)
    if [ -n "${FLY_APP_NAME:-}" ] && [ "${FLY_IDLE_SECONDS:-0}" != 0 ]; then
        python3 /opt/environment/platforms/fly/fly_web.py /usr/lib/node_modules/@openchamber/web
    fi
    [ -n "$OC_UI_PASSWORD" ] && OC_ARGS+=(--ui-password "$OC_UI_PASSWORD")
    # `serve` daemonizes itself and returns once the server is ready; the `||`
    # guard keeps a failed start from tripping `set -e` and killing the
    # container (same reason install-tools.sh treats tool installs as non-fatal).
    openchamber "${OC_ARGS[@]}" \
        >"$XDG_DATA_HOME/openchamber.log" 2>&1 \
        || { if [ -n "${FLY_APP_NAME:-}" ]; then exit 1; fi
             echo "[entrypoint] warning: OpenChamber failed to start (continuing without web UI)"; }
elif [ -n "${FLY_APP_NAME:-}" ]; then
    echo "[fly] missing OpenChamber" >&2
    exit 1
fi

# Optional central knowledge service; run the prebuilt volume binary only.
if [ "$profile" = railway ] && [ "${MEMORY_SERVICE_ENABLE:-0}" = 1 ]; then
    nohup /scripts/start-memory-service.sh </dev/null >>"$XDG_DATA_HOME/memory-supervisor.log" 2>&1 &
fi

# ---- Headless browser (Chrome for Testing, CDP only) ----
# Optional; opt out with BROWSER_ENABLE=0. Started AFTER OpenChamber so the browser can never
# compete with it for the boot window, and it starts no opencode process of its own — OpenChamber
# stays the sole opencode owner. No X server and no VNC: the agent drives it over loopback CDP,
# and a human step (QR/CAPTCHA/2FA) is answered in chat. Its profile lives on the volume so sign-ins survive a redeploy. Non-fatal: a
# failure here must not stop the container. See docs/interactive-browser.md.
if [ "${BROWSER_ENABLE:-1}" != 0 ] && [ -x /scripts/start-browser.sh ]; then
    /scripts/start-browser.sh || echo "[entrypoint] warning: interactive browser failed to start (continuing)"
fi

# ---- Feishu work assistant (lark-work-assistant) ----
# The assistant is the only long-connection consumer of the Feishu app: it answers every message,
# including questions asked inside an inspection report's topic (it reads the topic ledger that
# joops/feishu-bot's card.ts writes). The old feishu-bridge is retired — see
# scripts/start-lark-assistant.sh for why two long connections cannot coexist.
# Started AFTER OpenChamber because it talks to the embedded opencode server, and detached so a
# crashing assistant can never take the container down with it.
# Log: $XDG_DATA_HOME/lark-assistant/supervisor.log
# Opt out with LWA_ENABLE=0.
if [ "$profile" = railway ] && [ -x /scripts/start-lark-assistant.sh ]; then
    nohup /scripts/start-lark-assistant.sh >/dev/null 2>&1 &
fi

# ---- Keep the container alive ----
if [ -n "${FLY_APP_NAME:-}" ] && [ "${FLY_IDLE_SECONDS:-0}" != 0 ]; then
    export FLY_ALERT_APP_ID FLY_ALERT_APP_SECRET FLY_ALERT_OPEN_ID
    exec python3 -u /opt/environment/platforms/fly/fly_idle.py
fi
exec tail -f /dev/null
