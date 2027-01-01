# Browser self-check (headless Chrome over CDP)

**Question this answers: is there a *real, working* browser the agent can drive right now —
and is it the headless one, not some stray windowed instance holding the port?**

Run the block in §2; it opens a temporary page with synthetic content, screenshots only that page and removes the temporary file. Read §3 for
the failure catalogue, §4 for restore.

There is **no supervisor** for the browser: `start-browser.sh` runs once per boot and a
silent death stays silent until this check runs. `CDP green ≠ browser healthy` — a stale
process, a second instance, or a page-less browser all answer `/json/version`.

## 1. What "healthy" means here

| # | Signal | Why it matters |
| --- | --- | --- |
| 1 | CDP `/json/version` answers | the DevTools endpoint exists |
| 2 | the process carries `--headless` | it is the baked Chrome for Testing, not a leftover X client |
| 3 | at least one `page` target exists | the browser actually opened a tab |
| 4 | a CDP screenshot is a non-empty PNG | the renderer works, not just the browser process |
| 5 | the profile has `Default/Cookies` | sign-ins survive a redeploy |
| 6 | `pw` is on PATH | the agent's normal entry point works |

## 2. The check

```bash
set -u
PORT="${BROWSER_CDP_PORT:-9222}"
CDP="http://127.0.0.1:${PORT}"
PROFILE="${BROWSER_PROFILE_DIR:-/workspace/.opencode/config/chrome-profile}"
ok(){ printf 'PASS  %s\n' "$*"; }; no(){ printf 'FAIL  %s\n' "$*"; }

# 1. CDP endpoint
ver="$(curl -fsS --max-time 4 "$CDP/json/version" 2>/dev/null || true)"
if [ -n "$ver" ]; then
  ok "CDP $CDP answers — $(printf '%s' "$ver" | sed -n 's/.*"Browser": *"\([^"]*\)".*/\1/p')"
else
  no "CDP $CDP does not answer (see §3.1 / §3.2)"
fi

# 2. headless process
python3 - "$PROFILE" "$PORT" <<'PY'
from pathlib import Path
import sys
profile, port = sys.argv[1:]
for path in Path('/proc').glob('[0-9]*/cmdline'):
    try:
        args = path.read_bytes().split(b'\0')
    except OSError:
        continue
    if (f'--user-data-dir={profile}'.encode() in args and
            f'--remote-debugging-port={port}'.encode() in args):
        headless = any(arg in (b'--headless', b'--headless=new') for arg in args)
        print('PASS  headless Chrome' if headless else 'FAIL  unexpected browser mode', path.parent.name)
        break
else:
    print('FAIL  no process matches both the profile and CDP port')
PY

# 3. page target
pages="$(curl -fsS --max-time 4 "$CDP/json/list" 2>/dev/null | grep -c '"type": *"page"' || true)"
[ "${pages:-0}" -ge 1 ] && ok "$pages page target(s) open" || no "no page target open"

# 4. real render
tmp="$(mktemp -d)" || exit 1
node -e '
const { chromium } = require(process.argv[3]);
(async () => {
  const b = await chromium.connectOverCDP(process.argv[1], { noDefaults: true, isLocal: true });
  try {
    const page = await b.contexts()[0].newPage();
    try {
      await page.setContent("<h1>CDP render check</h1>");
      await page.screenshot({ path: process.argv[2], timeout: 5000 });
    } finally { await page.close(); }
  } finally { await b.close(); }
})().catch(e => { console.error(e.message); process.exit(1); });
' "$CDP" "$tmp/shot.png" "$(npm root -g)/playwright"
if [ -s "$tmp/shot.png" ]; then ok "CDP screenshot renders ($(wc -c <"$tmp/shot.png") bytes)"; else no "screenshot failed — check Playwright, CDP and renderer (§3.5)"; fi
rm -rf "$tmp"

# 5. persisted cookies
[ -s "$PROFILE/Default/Cookies" ] && ok "profile holds cookies ($(du -h "$PROFILE/Default/Cookies" | cut -f1))" \
  || no "no Default/Cookies yet (nobody has signed in, or the profile is not on the volume)"

# 6. pw
command -v pw >/dev/null 2>&1 && ok "pw on PATH" || no "pw missing (image predates this repo?)"

# 7. CJK fonts — blank boxes are silent otherwise
[ "$(fc-list 2>/dev/null | grep -ci cjk)" -gt 0 ] && ok "CJK fonts present" || no "no CJK font — Chinese pages render as boxes"
```

A healthy container prints six to seven `PASS` lines and no `FAIL`.

## 3. Failure catalogue

### 3.1 `CDP … does not answer`

```bash
tail -20 /tmp/chromium.log
```

- `no Chrome for Testing under /opt/ms-playwright` → the baked browser is missing (bad image,
  or `/opt` was not rebuilt): run `PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright playwright
  install --no-shell chromium`.
- `Failed to connect to the bus` lines are harmless (no D-Bus in the container).
- Nothing in the log at all → `start-browser.sh` never ran; check `BROWSER_ENABLE` and the
  entrypoint log for `[entrypoint] warning: interactive browser failed to start`.

### 3.2 `CDP` answers from the wrong thing

Port `9222` is loopback-only, so a foreign process is either a stray Chromium from an old
boot or something a script started on the same port:

```bash
ss -lntp | grep 9222
```

If `ss` is unavailable, check the process result in step 2. Identify the listener and confirm interruption is authorized before stopping any process. An unrelated listener must be left alone.

### 3.3 `another computer … is using this profile`

Chrome's singleton lock records hostname + pid, both of which change across a redeploy.
`start-browser.sh` clears stale locks when CDP is not answering. Before restarting, check for any process using the profile (repeat the `/proc` check above without the port condition). A live owner can have a different port. Do not remove locks from a live profile. For an authorized stop follow [the browser guide](interactive-browser.md), then restore once the owner has exited.

### 3.4 `no page target open`

The browser is alive but sits with no tab (a crashed renderer, or `about:blank` was closed).
Open one through CDP:

```bash
curl -fsS --max-time 4 "http://127.0.0.1:${BROWSER_CDP_PORT:-9222}/json/new?about:blank" -X PUT
```

### 3.5 `screenshot failed`

Check the Node error first. For `MODULE_NOT_FOUND` verify `npm root -g` and the global Playwright install. For a connection failure check the port and process. If the page opened but rendering timed out, check Chrome logs and shared memory settings before considering a restart.

### 3.6 `no Default/Cookies`

Nobody has signed in since the profile was created, **or** `BROWSER_PROFILE_DIR` points
outside the volume. Check:

```bash
df -h "${BROWSER_PROFILE_DIR:-/workspace/.opencode/config/chrome-profile}" | tail -1
```

## 4. Restore

```bash
BROWSER_ENABLE=1 bash platforms/docker/start-browser.sh
curl -fsS --max-time 4 "http://127.0.0.1:${BROWSER_CDP_PORT:-9222}/json/version"
```

Then re-run §2. If the binary is genuinely gone, repair it as in §3.1; the repair path is
also what `platforms/docker/install-tools.sh` does on boot.

## 5. History

- 2026-10-31 — a headless Chromium took over the shared profile/port while KasmVNC stayed up;
  CDP answered, no human could see or sign in, three days unnoticed. That incident is why
  signal 2 (the `--headless` flag with the volume profile) is explicit here.
- 2026-12-01 — KasmVNC, fluxbox and the X display were removed. The browser is headless by
  design now; a windowed instance would be a regression, and the human-step paths are a
  screenshot into chat (`interactive-browser.md` §3).
- 2026-12-01 — a stale `/tmp/.X1-lock` (left by an X server that died in place) made KasmVNC
  refuse to start and the boot-time browser came up dead, silently, for hours. The whole
  failure class is gone; the equivalent risk now is a stale `SingletonLock`, which
  `start-browser.sh` clears.
