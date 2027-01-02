# 容器兼容性与供应商记录

以下是历史实测记录。当前版本查环境仓库 `agent/runtime/versions.json`；实例清单用 `python3 agent/runtime/environment.py check <profile>`。容器初始化保留已有配置，更新由显式 `apply` 完成。文中旧版本、价格、授权状态和工具数量仅作排障背景。

- **Magic Context**: `agent/cortexkit/magic-context.jsonc` → `$XDG_CONFIG_HOME/cortexkit/magic-context.jsonc`. The installer adds the pinned package to the generated `opencode.jsonc`. Check the serving process with `opencode plugin list`.
  - **主动清理**：安装器在 Magic Context 后显式注册 `opencode/lib/context-reduce`，以便在 `context` 和 `generate` 钩子更新工具说明与系统指引。`ctx_reduce` 返回正数标记回执后，`execute.after` 等待本会话的内置 `/ctx-flush` 命令，下一次请求应用全队列清理。显式清理可移除最新输出并使提示缓存失效；自动回收保护仍按上游配置执行。`ctx_expand` 可恢复原文。命令接口不返回实际清理数量，重复标记也可能返回正数；命令异常时保留上游自动处理，不重试。升级后用仓库的 `tests/context_reduce_smoke.py` 检查实际请求。回退时移除安装器中该本地插件的注册并重新应用，保留 Magic Context。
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
    [a6api.md](a6api.md). The key lives in `auth.json` (`a6api`) or `A6API_API_KEY`; never in this repo.
  - **`gptge` (added 2026-11-14)** is V-API (`https://gpt.ge`, docs at `https://api-gpt-ge.apifox.cn`) at
    `https://api.gpt.ge/v1` (OpenAI-compatible, also serves Anthropic-native `/v1/messages`). Unlike a6api it exposes
    its whole catalogue (271 models) and does not override the system prompt: its `claude-opus-5-5` honours one,
    reports honest token counts and returns real tool calls, and its DeepSeek caches at 97 %. The price is the
    problem — `claude_max` bills $4/M in and $20/M out with $5/M cache writes (a 125k-token Opus call is $0.63),
    which is 37x a6api's Kiro resale, and the account held only $9.48 on 2026-11-14. DeepSeek is $0.5/M in,
    $2/M out, $0.01/M cache read (peak doubles the cache-read rate only). Model ids and prices are declared in
    `opencode.jsonc`; the group (`claude_kiro` 0.35x … `claude_max` 1x) is a token property set in the panel and a
    `group` field in the request body is silently ignored. Credentials are `GPTGE_API_KEY`,
    `GPTGE_ACCESS_TOKEN`, `GPTGE_USER_ID`; full vendor reference in [gptge.md](gptge.md).
  - **`opencode.jsonc` uses the v2 config shape**: `providers` (`package`/`settings.baseURL`/`modelID`/`capabilities`), `permissions`, `plugins`, `update`, `mcp.servers`, and title/summary models under `agents` (migrated 2026-10-26 from the deprecated v1 keys, which OpenCode 2 still *accepts* but no longer documents). Whatever shape is used, the file must stay free of retired v1 keys: one `configuration normalization diagnostic` (`kind=unsupported`) is emitted per retired key on **every** config/provider/model resolution. Carrying the v1-only fields (`provider.commandcode.models.*.release_date`/`reasoning`/`attachment` × 24 models, top-level `server`, `compaction.prune`) made the idle server log ~750 lines/s (~35 MB / 3 min) and hold both opencode processes at ~40%/~16% CPU. Those were removed 2026-09-24 and the provider still activates (verified). Re-add nothing retired.
  - **V2 discovery**: `$XDG_CONFIG_HOME/opencode/{skills,plugins,agents,commands}/` are read. Register tools through `ctx.tool.transform` in a plugin. OpenCode provides `@opencode/plugin`. Legacy unmanaged files may remain on a volume; review them separately.
  - **Hosted MCP servers** (added 2026-12-02): `mcp.servers` carries `railway`
    (`https://mcp.railway.com`, 114 tools), `vercel` (`https://mcp.vercel.com`, ~750 tools),
    `langsmith` (`https://api.smith.langchain.com/mcp`, 109 tools), `neon`
    (`https://mcp.neon.tech/mcp?readonly=true`, 60 tools) and `posthog`. CodeGraph now uses a
    local container plugin or desktop CLI. Code Mode groups MCP tools under `tools.<server>.*`, one line per
    server, not one schema per tool.
    **Railway rejects project tokens** — "the server requires a user identity for billing and
    audit trails" — so it is OAuth-only, and its credential lands in the `credential` table of
    `opencode.db` (`integration_id=mcp_<id>`, `type=oauth`, refresh token + expiry; the db is on
    the volume), **not** in `mcp-auth.json`. The browser half of the flow can run anywhere, because
    OpenCode listens on `127.0.0.1:<port>/callback`, which a laptop browser cannot reach — the
    callback URL must be returned through private input, never chat. **Drive it from the API, not `opencode mcp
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
    write by design. Provision both files separately on a fresh volume. The installer leaves
    `opencode/secrets/` unmanaged. Railway's `posthogCallback` adds OAuth port 34569 and its
    public redirect URI to that instance only.
  - **`CLAUDE.md` is ignored**: OpenCode 2 reads project instructions from `AGENTS.md` only. `agent/` therefore ships no `CLAUDE.md`, and adding one would have no effect.
  - **Session db generation matters**: v1 dbs have `message`/`part` tables, v2 has `session_message`/`session_inbox`. The v2 core can still read a v1 db, but **magic-context refuses it** (`expected v2, found v1; refusing generation-specific database access`), which interrupts every turn silently (the UI only says "OpenCode interrupted this reply"). `entrypoint.sh` detects this via `node:sqlite` table names and renames the file to `opencode.db.v1-backup-<timestamp>` (keeping only the newest), so v2 recreates a fresh db. Both the core and the plugin hardcode the `opencode.db` filename, and the plugin ignores `OPENCODE_DB`, so relocating the db is not an option.
  - **Exact plugin versions**: OpenCode once kept resolving `@latest` to cached 0.42.6 after 0.45.0 shipped. That left sessions exposed to the pre-0.43.0 attachment failure (cortexkit/magic-context#517). Verify the serving process with `opencode plugin list`; multiple builds may coexist in the cache.
  - **Commands and skills** have separate registries. OpenChamber 2.0.0 treated leading skill names as commands (issue #3877, fixed in 2.0.1). Keep `ctx-clean` and `ctx-reduce` as distinct commands; avoid same-name wrappers for skills.
