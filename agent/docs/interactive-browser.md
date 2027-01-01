# Headless browser in the debian-dev container (CDP only)

> Supersedes the KasmVNC setup. The decision record behind dropping X/VNC is
> `docs/container-browser-gui.md`; this file is the runbook.

One Chrome for Testing build runs headless, on loopback, with a persistent profile on the
volume. Everything an agent does goes through the **DevTools Protocol** (`pw <cmd>`,
`connectOverCDP`); there is no X server, window manager or VNC client.

| Piece | What | Port |
| --- | --- | --- |
| Chrome for Testing | `$PLAYWRIGHT_BROWSERS_PATH/chromium-*/chrome-linux64/chrome` (`/opt/ms-playwright`), baked into the image | — |
| CDP | `--remote-debugging-port`, bound `127.0.0.1` only | `9222` (`BROWSER_CDP_PORT`) |
| Profile (cookies, sign-ins) | `$BROWSER_PROFILE_DIR` on the volume | — |
| `pw` | `platforms/docker/pw` → `/usr/local/bin/pw`: idempotent `attach --cdp` + subcommand | — |

## 1. Start / stop

First run the [browser check](browser-self-check.md) if the browser appears unhealthy. `entrypoint.sh` runs `platforms/docker/start-browser.sh` once per boot (unless `BROWSER_ENABLE=0`).
The script is idempotent: it no-ops when CDP already answers.

```bash
bash platforms/docker/start-browser.sh      # start (or no-op)
curl -fsS --max-time 4 "http://127.0.0.1:${BROWSER_CDP_PORT:-9222}/json/version"
```

Stopping this browser interrupts every attached session. Only stop it when authorized: identify the main Chrome process by its exact profile directory, confirm its PID and send `TERM` to that PID. For normal cleanup close only the temporary tab you created.

Log: `/tmp/chromium.log`.

## 2. What it looks like on the command line

```bash
bash platforms/docker/start-browser.sh
# [browser] starting headless Chrome (Google Chrome 156.x) on 127.0.0.1:9222
# [browser] CDP responding on 127.0.0.1:9222 — Chrome/156.0.8078.108
# [browser] playwright cli default endpoint -> http://127.0.0.1:9222
```

Use a new tab: `pw tab-list`, `pw tab-new <url>`, `pw snapshot`,
`pw click e15`, `pw eval "document.title"`, `pw screenshot --filename=<file>`.

## 3. Human steps (QR code, CAPTCHA, 2FA, device pairing)

Use a screenshot in chat for QR codes and other visual prompts.

```bash
pw tab-new https://example.com/login
pw screenshot --filename=/tmp/opencode/login.png
```

Check the screenshot for unrelated account details before sharing it with the user. Collect passwords and one-time codes through the private input control. Verify the resulting page state in the task tab. Keep CDP on loopback only; never publish its port.

## 4. Why this replaced KasmVNC

- **One layer fewer.** Chrome headless needs no X server, no window manager, and no VNC
  front end, so the whole failure class (display locks, unmapped windows, VNC passwords,
  `SingletonLock` fights between the view and the agent) is gone.
- **Smaller.** Debian's chromium + `chromium-l10n` + `chromium-common` + KasmVNC + fluxbox
  was ~480 MB installed; Chrome for Testing is a ~210 MB download.
- **Idle cost.** A windowed Chromium under Xvnc measured ~1.2 GB RSS in this container for a
  single blank page; headless is a fraction of that.

What it gives up: a human cannot *watch* the browser in real time. That capability is
replaced, not lost — §3 above covers the two cases that actually needed it.

## 5. Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `BROWSER_ENABLE` | on | `0` skips the browser entirely at boot |
| `BROWSER_CDP_PORT` | `9222` | DevTools port, loopback only |
| `BROWSER_PROFILE_DIR` | `/workspace/.opencode/config/chrome-profile` | persistent profile |
| `BROWSER_URL` | `about:blank` | start page |
| `BROWSER_LOCALE` | `zh-CN` | `--lang` / `--accept-lang` |
| `BROWSER_WINDOW_SIZE` | `1600,900` | headless viewport |
| `BROWSER_BLOCK_HOSTS` | ad/tracker list | resolved to `0.0.0.0` |
| `PLAYWRIGHT_BROWSERS_PATH` | `/opt/ms-playwright` | where the baked browser lives |

`dev`'s ad/tracker blocking is kept on purpose: on ad-heavy pages (mcmod.cn) an ad iframe
navigates the top frame to googleads, which aborts our own navigation and spawns dozens of
processes.

## 6. Installing the browser (image build and repair)

The image bakes it:

```dockerfile
ENV PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright
RUN apt-get update -o Acquire::Languages=none \
 && playwright install --with-deps --no-shell chromium \
 && apt-get clean && rm -rf /var/lib/apt/lists/*
```

`--no-shell` skips the deprecated headless-shell build (we run `--headless=new`); `--with-deps`
installs the system libraries, which no longer arrive through Debian's chromium package.
`platforms/docker/install-tools.sh` repeats the install only when the baked copy is missing.

## 7. Troubleshooting

| Symptom | Cause | Fix |
| --- | --- | --- |
| `no Chrome for Testing under …` | browser not baked / wrong path | `PLAYWRIGHT_BROWSERS_PATH=/opt/ms-playwright playwright install --no-shell chromium` |
| `CDP not responding` after start | Chrome exited at launch | `tail -20 /tmp/chromium.log`; a "profile is already in use" line means a stale `SingletonLock` — `start-browser.sh` removes it, but check for a second instance |
| `another computer … is using this profile` | singleton lock from a previous container | `rm -f $BROWSER_PROFILE_DIR/Singleton*` and restart |
| CDP answers but pages are blank | fonts missing | `fc-list \| grep -ci cjk` — `fonts-noto-cjk` must be installed |
| Text renders as boxes | same as above | install `fonts-noto-cjk` |
| `pw` cannot attach | browser down or `PW_CDP` wrong | `curl -s $PW_CDP/json/version` |

## 8. Verification checklist

- [ ] `curl -s 127.0.0.1:9222/json/version` returns a `Browser` string
- [ ] The [process check](browser-self-check.md) matches the headless flag, profile and port.
- [ ] `pw tab-list` works after attaching
- [ ] `pw screenshot --filename=/tmp/t.png` produces a non-empty PNG
- [ ] the profile contains `Default/Cookies` (sign-ins persist)
- [ ] after a redeploy: the same cookie database is still there
- [ ] `BROWSER_ENABLE=0` leaves `9222` closed
