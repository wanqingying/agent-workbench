# 容器兼容性与供应商记录

以下为旧版容器实测记录。升级前核对目标版本和当前配置，部署流程见项目 README。

- **magic-context** is configured (user-level) at `agent/cortexkit/magic-context.jsonc` → `$XDG_CONFIG_HOME/cortexkit/magic-context.jsonc`, with its store at `$XDG_DATA_HOME/cortexkit/magic-context/context.db` (on the volume; ~270 MB and growing). The plugin itself is **pinned to `0.49.161`** in `opencode.jsonc`'s `plugins` (see the version-pair note). Four things to keep straight:
  - **Two different `compaction` keys, two different files.** `compaction.auto: false` in `opencode.jsonc` turns OFF OpenCode's native compaction; `compaction.enabled: true` in `magic-context.jsonc` is magic-context's own switch saying MC owns the window. Both are pinned so neither an upstream default change nor a cloned repo can hand the window back to native compaction.
  - **`fail_closed_blocking: true` is deliberate.** When MC cannot operate (schema fence after a version skew, storage open/migration failure) it blocks the primary turn with a loud recovery error instead of silently degrading to native compaction. A turn that dies with an unexplained "OpenCode interrupted this reply" is usually a blocked turn — run `npx @cortexkit/magic-context@latest doctor --harness opencode` to read the real reason.
  - **Hidden agents have no built-in fallback chain** (a failing primary is retried, never replaced), so the config carries explicit `fallback_models` for both the historian and the dreamer. `dreamer.tasks` lists every task explicitly, including two pinned OFF: `compress-cues` (serves only the experimental `mural`, which is off) and `maintain-docs` (our docs are hand-maintained in git).
  - **No boot-time housekeeping is needed any more.** MC requires **OpenCode ≥ 2.0.22** for hidden runs and deletes each dreamer/historian child through the native session API when the run ends, "whether or not the host runs as a service" — so `entrypoint.sh` no longer runs `doctor --fix`, which also removes the only automatic source of an orphaned `opencode serve --service` (~500 MB + its own codegraph MCP tree, holding both store files). Verified 2026-10-19 on OpenCode 2.0.32 + MC 0.49.12: historian and dreamer both ran after boot and created no new `metadata.magic_context = "hidden-run"` session. Rows from before 2026-10-12 are legacy children the doctor's recorded inventory can no longer reach; list them with `npx @cortexkit/magic-context@latest doctor list-hidden-sessions`.
  - **The default model must name an enabled provider.** `disabled_providers` is honored at runtime and
    OpenChamber writes it into `$XDG_CONFIG_HOME/opencode/opencode.jsonc` when a provider is switched off in
    its settings UI — so a top-level `model` (or `agents.title`/`agents.summary`) pointing at a disabled
    provider fails with `Model unavailable: <provider>/<model>` (OpenChamber reports it as 503
    `small-model-unavailable` for title/summary). **Three providers are enabled here**: `opencode-go`,
    `a6api` and `gptge` (two reseller gateways; see the notes below). `disabled_providers` lists commandcode, deepseek,
    github-copilot and opencode, so every model reference — the top-level `model`, `agents.title`/`agents.summary`
    and magic-context's historian/dreamer primaries and fallbacks — must name an `opencode-go/*`, `a6api/*` or
    `gptge/*` model; the defaults stay on `opencode-go` because both resellers run off a small prepaid balance.
    The `providers.commandcode.models` block is kept but inert while the provider is disabled. Its
    capabilities/limits/cost are aligned field-by-field with models.dev's own `commandcode` provider
    (2026-12-14); the 21 ids that provider lists are exact matches, and the four it does not list
    (`xiaomi/mimo-v2.5`, `xiaomi/mimo-v2.5-pro`, `meituan/LongCat-2.0:free`, `poolside/laguna-s-2.1-free`)
    keep their Command Code catalogue values. Never add v1 keys here — see the diagnostic note below.
  - **`a6api` (added 2026-11-13)** is a reseller at `https://a6api.vip/v1` (OpenAI-compatible) whose catalogue
    is whatever its token whitelist happens to authorise — 193 ids are listed by `/api/pricing`, five were allowed
    on 2026-12-15 (`deepseek-v4.1-flash-1214`, `gpt-6.1-sol`, `gpt-6.3-astra`, `muse-ember-1.1`,
    `nano-banana-2.1`) and everything else answers `403 model_not_allowed`. The list churns daily:
    `deepseek-v4.1-flash-1017` and `gpt-6.1-terra` (allowed 12-14) were refused on 12-15. Only two chat
    models are declared. Their available variants are `none/low/high/max` for
    `deepseek-v4.1-flash-1214` and `low/medium/high/xhigh/max` for `gpt-6.3-astra`;
    neither model forces a default effort. `gpt-6.1-sol` is still whitelisted but no longer listed in the config. Its ids are its own — the
    1214 build is the only DeepSeek id it takes now, and the shorter `deepseek-v4.1-flash` answers
    `400 model_not_allowed`. (`opencode-go/deepseek-v4.1-flash` tracks the same 1214 build per
    models.dev's `canonical_model_id`, with no config change needed there.) Measured against
    `opencode-go/deepseek-v4.1-flash` it is the *same* model (identical `prompt_tokens` on every probe) and scores
    the same 5/5 on system-prompt adherence, but it is faster (1.8 s vs 3.6 s on a 20k prompt) and cheaper per
    token. Its DeepSeek cache holds less well than Go's (~88% hit against 99.6%), and the marketplace reroutes
    between channels, so the `cost` block in `opencode.jsonc` is a measurement with a date on it, not a list price.
    Per-model capabilities (tools, image, PDF, `reasoning_effort`, long-context tiers) and the price table live in
    `docs/a6api.md`. The key lives in `auth.json` (`a6api`) or `A6API_API_KEY`; never in this repo.
  - **`gptge` (added 2026-11-14)** is V-API (`https://gpt.ge`, docs at `https://api-gpt-ge.apifox.cn`) at
    `https://api.gpt.ge/v1` (OpenAI-compatible, also serves Anthropic-native `/v1/messages`). Unlike a6api it exposes
    its whole catalogue (271 models) and does not override the system prompt: its `claude-opus-5-5` honours one,
    reports honest token counts and returns real tool calls, and its DeepSeek caches at 97 %. The price is the
    problem — `claude_max` bills $4/M in and $20/M out with $5/M cache writes (a 125k-token Opus call is $0.63),
    which is 37x a6api's Kiro resale, and the account held only $9.48 on 2026-11-14. DeepSeek is $0.5/M in,
    $2/M out, $0.01/M cache read (peak doubles the cache-read rate only). Model ids and prices are declared in
    `opencode.jsonc`; the group (`claude_kiro` 0.35x … `claude_max` 1x) is a token property set in the panel and a
    `group` field in the request body is silently ignored. Credentials are `GPTGE_API_KEY`,
    `GPTGE_ACCESS_TOKEN`, `GPTGE_USER_ID`; full vendor reference in `docs/gptge.md`.
  - **`opencode.jsonc` uses the v2 config shape**: `providers` (`package`/`settings.baseURL`/`modelID`/`capabilities`), `permissions`, `plugins`, `update`, `mcp.servers`, and title/summary models under `agents` (migrated 2026-10-26 from the deprecated v1 keys, which OpenCode 2 still *accepts* but no longer documents). Whatever shape is used, the file must stay free of retired v1 keys: one `configuration normalization diagnostic` (`kind=unsupported`) is emitted per retired key on **every** config/provider/model resolution. Carrying the v1-only fields (`provider.commandcode.models.*.release_date`/`reasoning`/`attachment` × 24 models, top-level `server`, `compaction.prune`) made the idle server log ~750 lines/s (~35 MB / 3 min) and hold both opencode processes at ~40%/~16% CPU. Those were removed 2026-09-24 and the provider still activates (verified). Re-add nothing retired.
  - **Only the v2 discovery paths exist** (verified against 2.1.4 by loading a probe file in each place): `$XDG_CONFIG_HOME/opencode/{skills,plugins,agents,commands}/` are read; **`tools/` is not** — a custom tool must be a plugin calling `ctx.tool.transform`, and the plugin SDK (`@opencode/plugin`) is supplied by the host, so a local plugin needs no `node_modules`. `tui.jsonc` is likewise dead (v2 reads `cli.json`). Files whose plugins are not in `plugins` (`dcp.jsonc`, `smart-voice-notify.jsonc`) and the v1 `tools/` tree were removed 2026-10-26 — `entrypoint.sh` prunes them from the volume, because the bootstrap copy never deletes.
  - **Hosted MCP servers** (added 2026-12-02): `mcp.servers` carries `railway`
    (`https://mcp.railway.com`, 114 tools), `vercel` (`https://mcp.vercel.com`, ~750 tools),
    `langsmith` (`https://api.smith.langchain.com/mcp`, 109 tools), `neon`
    (`https://mcp.neon.tech/mcp?readonly=true`, 60 tools) and `posthog` beside the local
    `codegraph`. Code Mode groups each under `tools.<server>.*`, so the prefix pays one line per
    server, not one schema per tool.
    **Railway rejects project tokens** — "the server requires a user identity for billing and
    audit trails" — so it is OAuth-only, and its credential lands in the `credential` table of
    `opencode.db` (`integration_id=mcp_<id>`, `type=oauth`, refresh token + expiry; the db is on
    the volume), **not** in `mcp-auth.json`. The browser half of the flow can run anywhere, because
    OpenCode listens on `127.0.0.1:<port>/callback`, which a laptop browser cannot reach — the
    sign-in page's address-bar URL is pasted back. **Drive it from the API, not `opencode mcp
    auth`**: the CLI cancels its attempt when its process ends, so a code pasted a minute later has
    no receiver (measured twice: `integration oauth attempt closed reason=cancelled`). Instead
    `POST /api/integration/<integrationID>/connect/oauth` with `{"methodID": "<same id>"}` returns
    `{attemptID, url, expires}` (10 min); after sign-in,
    `POST .../connect/oauth/<attemptID>/complete` with `{"code": "<the whole callback URL or the
    bare code>"}` answers 204 and the credential appears. `opencode mcp list` is **not**
    authoritative here — it keeps printing `railway needs authentication` while `GET /api/mcp`
    reports `connected`; trust the API (or a real `whoami` call). **Vercel accepts the account
    token as a bearer**, so it sets `oauth: false` + `Authorization: Bearer {env:VERCEL_TOKEN}`,
    never prompts, and is dead without that variable (a Railway service variable, not a repo file).
    **LangSmith and Neon authenticate from files on the volume**
    (`{file:$XDG_CONFIG_HOME/opencode/secrets/{langsmith,neon}-api-key}`, mode 600, never in the
    repo or the image): LangSmith sends `X-Api-Key` and requires the workspace **UUID** on nearly
    every tool (`bc547cb0-7658-4042-9cc6-aafa38588871` for Joops AI — the organization ID is
    refused), Neon sends `Authorization: Bearer` against the read-only endpoint, whose tools cannot
    write by design. The bootstrap copy overwrites files but never deletes, so `secrets/` survives
    a redeploy; a **fresh** volume has neither file and both servers then fail to connect, which is
    the same fresh-volume gap `VERCEL_TOKEN` has. `posthog` carries its own `oauth` block (fixed
    `callback_port` 34569 plus a `redirect_uri` on the public domain): commit it with the server or
    the next redeploy drops the authorization config.
  - **`CLAUDE.md` is ignored**: OpenCode 2 reads project instructions from `AGENTS.md` only. `agent/` therefore ships no `CLAUDE.md`, and adding one would have no effect.
  - **Session db generation matters**: v1 dbs have `message`/`part` tables, v2 has `session_message`/`session_inbox`. The v2 core can still read a v1 db, but **magic-context refuses it** (`expected v2, found v1; refusing generation-specific database access`), which interrupts every turn silently (the UI only says "OpenCode interrupted this reply"). `entrypoint.sh` detects this via `node:sqlite` table names and renames the file to `opencode.db.v1-backup-<timestamp>` (keeping only the newest), so v2 recreates a fresh db. Both the core and the plugin hardcode the `opencode.db` filename, and the plugin ignores `OPENCODE_DB`, so relocating the db is not an option.
  - **Why the plugin spec is exact.** Below 0.43.0, attaching an **image** on OpenCode 2 killed the session — every subsequent turn failed with `Failed to drain Session: Error: Schema validation failed` (stack frame `SessionModelRequest.prepare`), text-only prompts included (upstream cortexkit/magic-context#517). The underlying trap is that opencode **caches** the version it resolved for a plugin spec (`~/.cache/opencode/npm/<pkg>@<spec>/<timestamp>/`) and never re-resolves a tagged spec, so an `@latest` entry could sit on a stale build indefinitely (observed on the dev container: 0.42.6 still in place while 0.45.0 was published). An exact spec removes that class of drift; `entrypoint.sh` additionally prunes any cached build that is not the pinned one, so an older pin left on a long-running container cannot be served. To check what is actually running: `node -e 'console.log(require(process.argv[1]+"/package.json").version)' "$(ls -d ~/.cache/opencode/npm/@cortexkit/opencode-magic-context@0.49.161/*/node_modules/@cortexkit/opencode-magic-context | head -1)"`.
  - **A `/skill` at position 0 works from OpenChamber 2.0.1 on** (it was broken in 2.0.0, upstream issue #3877). 2.0.0 routed any message whose first character is `/` through `POST /api/session/{id}/command`, but OpenCode 2's command endpoint resolves **only the command registry**, which is completely separate from the **skill registry** — so a leading skill name always 404'd with `Command not found: <skill>`. 2.0.1's chat router instead attaches a recognized skill to a normal prompt (`skills: [{id}]`, which injects the full skill body) — commit `61e6535`, PR #3895, plus `7f01569` "load skills live before routing a leading /skill". `/skill` mid-message (`请用 /req-to-ship 处理 …`) and the one-leading-space form (` /req-to-ship …`) still work. `agent/opencode/commands/` stays intentionally absent — a command with the same name would shadow the native skill path, so no `/skill` wrapper commands.
