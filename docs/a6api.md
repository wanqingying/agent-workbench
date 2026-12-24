# a6api

Vendor reference for the `a6api` reseller gateway: what it authorises, how its
money works, which of its APIs are actually reachable with the credentials this
container holds, and the traps that cost time to find. Everything below was
measured against the live service on 2026-11-13/14 unless marked otherwise.

## What it is

A New API fork with a marketplace layer on top (`marketplace_*`, `pin_*` and
`supplier_*` fields appear in every log row). Two separate API surfaces:

| Surface | Base | Auth |
| --- | --- | --- |
| Inference (OpenAI-compatible) | `https://a6api.vip/v1` | `sk-` token: `Authorization: Bearer <key>` |
| Dashboard / management | `https://a6api.vip/api/*` | system access token **plus** `New-Api-User: <user id>` |

The inference surface also documents `https://api.a6api.vip` and a native path
(`/v1/messages`, `/v1beta/models/{model}:generateContent`); its own docs list
exactly nine operations: `/chat/completions`, `/responses`, `/v1/messages`,
`/v1beta/models/{model}:generateContent`, `/images/generations`, `/embeddings`,
`/rerank`, `/models`, and `/realtime` (WebSocket).

The dashboard is a SPA at `/ui/new/`; its 66 JS chunks carry the whole
management API surface (106 paths), which is how the inventory below was found —
the published docs only cover inference.

## Credentials

Three values, all on the Railway service (never in this repo):

| Env var | What it is |
| --- | --- |
| `A6API_API_KEY` | the `sk-` inference token (also mirrored in `auth.json` under `a6api`) |
| `A6API_ACCESS_TOKEN` | the dashboard **system access token**, created in the console under 个人设置 → 系统访问令牌 |
| `A6API_USER_ID` | the numeric user id (`44964` here), required as the `New-Api-User` header |

The header is not optional and not a formality: the dashboard API authenticates
the token first, then compares the header against the token's own user.

| Response | Meaning |
| --- | --- |
| `dashboard_auth_access_token_invalid` | token wrong, revoked or expired — or the request tripped the gateway's own guard (a burst of ~40 rapid GETs was enough once) |
| `dashboard_auth_user_id_missing` | no `New-Api-User` header |
| `dashboard_auth_required` … `does not match logged in user` | header present but wrong |

Treat the access token as short-lived and cheap to replace: regenerating it in
the console invalidates the previous one immediately.

## Money

**Quota unit: 500000 quota = $1.** Every dashboard field named `quota` or
`*_quota` is in that unit; `micros` fields are millionths of a dollar.

Two independent ceilings apply, and the smaller one wins:

| Ceiling | Endpoint | Measured (2026-11-14) |
| --- | --- | --- |
| Account balance | `/api/user/self` → `quota` | `4629199` = **$9.258** |
| Token allowance | `/api/token/search` → `remain_quota`, `unlimited_quota` | `1128832` = **$2.258**, `unlimited_quota: false` → hard cap |

So the binding limit for inference is the token, not the account: at the token's
remaining balance the key dies with `token_quota_exhausted` long before the
account is empty.

Aggregate billing is also readable with the `sk-` key alone — note the unit here
is **cents**, and the date parameters are ignored:

```
GET /v1/dashboard/billing/usage        -> {"object":"list","total_usage":74.1602}   // 74.1602 cents
GET /v1/dashboard/billing/subscription -> {"soft_limit_usd":2.999266,"hard_limit_usd":2.999266,"access_until":1802361540}
```

`total_usage` is a lifetime total for the token, and it reconciles exactly with
the sum of the per-request rows (`370801` quota = `$0.7416` = 74.16 cents),
which is the cross-check to run whenever the dashboard looks wrong.

### Price points measured

Current token prices, read from each request's own
`other.marketplace_price_*_micros` (micros per million tokens) and cross-checked
against the billed `quota` (2026-12-15). `model_ratio` is the same number in
New API's unit: price per million = `model_ratio × 2` for input, times
`completion_ratio` for output.

| Model | Input | Output | Cache read | Cache write (default / 1 h TTL) |
| --- | --- | --- | --- | --- |
| `deepseek-v4.1-flash-1214` | `$0.0195`/M | `$0.078`/M | `$0.00039`/M | `$0` / `$0.0312`/M |
| `gpt-6.1-sol` | `$0.035`/M | `$0.175`/M | `$0.00175`/M | `$0` / `$0.056`/M |
| `gpt-6.3-astra` | `$0.05`/M | `$0.25`/M | `$0.0025`/M | `$0` / `$0.08`/M |
| `nano-banana-2.1` image | **$0.0054** per request | — | — | marketplace per-request billing: supplier `$0.0045` + 20 % markup (`quota: 2700`) |

The 1 h cache write is exactly 1.6× the input price on every model; the default
TTL writes are not billed at all, which is why `cost.cache.write` is `0` in
`opencode.jsonc`. Prices are the **routed channel's**, so they move when the
marketplace reroutes — and it reroutes per request: of two `gpt-6.3-astra`
requests seconds apart, one billed `50000`/`250000` and the next `59500`/`297500`
on a different channel (×1.19). On its first day `deepseek-v4.1-flash-1214`
split 7 requests at `19500`/`78000`/`390` micros against 9 at
`57174`/`228696`/`1144` — a 2.9× spread, so the table shows the cheap tier the
token's `routing_preference: cheap` asks for. Treat the table as a dated
measurement, not a list price.

`gpt-6.x` also carries `long_context_pricing` in the panel: input and cache read
×2, output ×1.5, above `272000` tokens (`gpt-6.1-sol`: above `500000`). Those
multipliers are declared as `cost[]` tiers.

Normalised to one agent-workload token (h = 0.98 cache hit,
k = 0.004 output per input, the formula in `ai-model-pricing.md`), per million
input tokens: DeepSeek 1214 `$0.00108`, Sol `$0.00312`, Astra
`$0.00445` — i.e. Sol 2.9× and Astra 4.1× DeepSeek at the cheap tier (about
3× pricier again on the expensive tier).

**Peak pricing doubles the bill**: `/api/marketplace/peak-schedule` reports
`multiplier_bps: 20000` (×2) for `weekdays: [1,2,3,4,5]` in the windows
`09:00–12:00` and `14:00–18:00`, interpreted in **Beijing time** (verified by
`next_switch_at` decoding to `2026-11-16T01:00:00Z` = 09:00 Beijing). Moving a
long-context job from 09:00 to 08:30 halves it.

Commission on referrals is `300` bps (3 %).

## Model access is whitelisted per token

`/api/token/search` exposes the token's own limits. Measured 2026-12-15:

```jsonc
{
  "name": "TUYY", "id": 203422, "status": 1,
  "remain_quota": 8912985, "unlimited_quota": false,
  "model_limits_enabled": true,
  "model_limits": "nano-banana-2.1,gpt-6.1-sol,gpt-6.3-astra,deepseek-v4.1-flash-1214,muse-ember-1.1",
  "group": "", "routing_preference": "cheap", "pricing_strategy": "auto",
  "pricing_custom_pct": 50, "routing_allow_fallback": true,
  "expired_time": 1802361540
}
```

Consequences worth remembering:

- `/v1/models` lists exactly the whitelist, so "the gateway has no image
  models" is the wrong reading — `/api/pricing` lists 193 ids and every one
  outside the whitelist answers `403 model_not_allowed`.
- **The whitelist changes without notice.** On 2026-12-14 `claude-opus-5-5` and
  `gpt-6.2-sol` were authorised in the morning and answered `403` by afternoon;
  overnight `deepseek-v4.1-flash-1017` and `gpt-6.1-terra` joined them and
  `deepseek-v4.1-flash-1214` + `muse-ember-1.1` appeared. A model that worked
  this morning can be gone by lunch, so never treat a declared id as permanent.
- Model ids must be written exactly. `deepseek-v4.1-flash` (the upstream name)
  answers `400 model_not_allowed`; the token's id carries the date suffix.
- Routing is configured for price: `routing_preference: cheap`,
  `pricing_strategy: auto`, `routing_allow_fallback: true`.

## Model catalogue and probed capabilities (2026-12-15)

The config declares two chat models. Their available reasoning efforts are
`none/low/high/max` for `deepseek-v4.1-flash-1214` and
`low/medium/high/xhigh/max` for `gpt-6.3-astra`; neither model forces a default
effort. `gpt-6.1-sol` remains whitelisted but is no longer listed.

Each model below was probed with a raw `/v1/chat/completions` call **and**
through OpenCode 2.5.1, using the same four checks: a tool call plus its tool
result round-trip, a PNG drawn with the characters `A7K9` sent as an
`image_url` data URI, that same PNG rendered into a PDF sent as a `file` part,
and every `reasoning_effort` value the model advertises.

| Model | Tools | Image | PDF | `reasoning_effort` | Limits (models.dev) | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| `deepseek-v4.1-flash-1214` | yes | yes (`A7K9` via OpenCode; `H7K9` on one raw probe) | **no** — file part dropped, model says no PDF attached | `none` `low` `high` `max` | 1,048,576 / 384 k | streams reasoning in `reasoning_content`; must be echoed back on prior assistant turns. The 1017 build did read PDFs; this one does not |
| `gpt-6.1-sol` | yes | mostly — read `A749` / `A7r9` | yes | `low` … `max` | 1.05 M / 922 k / 128 k | pixels arrive, OCR of small glyphs is worse than Astra |
| `gpt-6.3-astra` | yes | yes (`A7K9` exact, 2/2) | yes | `low` … `max` | 1.05 M / 922 k / 128 k | flagship; **audio is dropped** (see below) |
| `muse-ember-1.1` | yes | no (answers narration, `image_tokens: 0`) | not probed | accepted, reasoning tokens barely move | — | authorised but **not declared**: a one-word prompt bills 3,104 prompt tokens (~3 k injected system prompt), views no images, and answers 502/503 intermittently. Re-probe before declaring it |
| `nano-banana-2.1` | — | — | — | — | — | image generation only; see the blocker below |

Two capability facts worth having measured rather than assumed:

- **`reasoning_effort` is the field that works**, not `reasoning: {effort}`.
  Every model accepted values outside its own list without erroring, so
  "returns 200" proves nothing; what proves it is the reasoning-token count
  moving (`gpt-6.2-sol` at `high` reported 24 reasoning tokens, at `low` none).
  OpenCode 2.5.1 sends `reasoning_effort` for a `#variant`, verified against a
  local echo server: `-m model#high` → `"reasoning_effort": "high"`.
- **Audio is not usable despite models.dev.** `gpt-6.3-astra` declares `audio`
  input and `$8`/M audio pricing upstream, but a 1 s 440 Hz WAV sent as
  `input_audio` is dropped by this gateway — 21 prompt tokens, and the model
  answers "Please upload the audio". `audio` is therefore left out of the
  declared `capabilities.input` for it.

`nano-banana-2.1` stays out of OpenCode's catalogue: the endpoint still returns
an item with `url`, `b64_json` **and** `revised_prompt` (re-measured
2026-12-14), and OpenCode decodes the OpenAI images body strictly, so a
`type: "image"` model would fail at generation time. The `image_generate` tool
talks to the endpoint directly.

## Images: what the endpoint actually does

Measured with `nano-banana-2.1`:

| Behaviour | Result |
| --- | --- |
| `size: "1024x1024"` | 1024×1024 |
| `size: "1792x1024"` | **2752×1536** (the gateway maps size to an aspect, not to the pixel count asked for) |
| `size: "1024x1792"` | 1536×2752 |
| `n: 2` | silently ignored — always one image |
| output format | JPEG |
| latency | 10–24 s |
| `response_format: "b64_json"` | supported; the default is a temporary `console.prompt-hubs.com` URL that expires, so download immediately |
| image-to-image | `POST /v1/images/edits`, multipart, repeated `image` fields |
| Chinese prompts | fine |

### Why OpenCode's own image model cannot drive it

`experimental.image_generate` plus a `type: "image"` model is supported and does
load (`GET /api/model?types=image` lists the model), but every call fails with
`OpenAI Images returned an invalid response`: each item in the response carries
`revised_prompt` (plus an empty `b64_json`/`url` sibling) and OpenCode decodes
the OpenAI images body strictly. No config key drops a response field, and
`@opencode/ai/providers/openai` has no image route at all (`openai/images2` is
not even resolvable).

That is why the container talks to the endpoint itself:
`opencode-config/opencode/lib/image-gen.ts` + `plugins/image-gen/` expose the
`image_generate` tool, and the config deliberately declares **no** image
provider.

## Consumption logs

`GET /api/log/self` with the dashboard token; rows are newest-first.

```jsonc
{
  "id": 1, "created_at": 1794616379, "type": 2,
  "model_name": "nano-banana-2.1", "quota": 2700,
  "prompt_tokens": 68, "completion_tokens": 808, "use_time": 20,
  "token_name": "TUYY", "channel_name": "Channel ID 6763",
  "content": "大小 1792x1024, 品质 standard, ... 单次市场价 0.005400 USD，数量 1",
  "other": "{\"request_path\":\"/v1/images/generations\",\"marketplace_price_micros\":5400,\"pin_status\":\"active\", ...}"
}
```

Two pagination traps, both measured:

- **`p` is 1-based here** (upstream New API is 0-based): `p=1` is the first page,
  `p=0` behaves like `p=1`.
- `page_size` is capped at **100**, and a `p` past the end returns an **empty
  page**, not an error — so a loop must stop on `items.length === 0` as well as
  on the reported `total`.

Related endpoints: `/api/log/self/stat` (`{quota, rpm, tpm}` — the cheap health
check), `/api/log/self/filter-options` (`models`, `tokens`), and the export pair
`/api/log/self/export-tasks` + `/export` (CSV; the POST was not exercised).

`scripts/a6api-logs.mjs` wraps all of this: it pages the full history, groups by
model/day/hour/endpoint, and prints either a summary or `--json` with the raw
rows.

## Management API inventory

106 paths recovered from the SPA bundle, grouped by what they are for. "Works"
means measured `200` with the current token; the write methods (POST/PUT/DELETE)
were deliberately not exercised, so their status is unknown.

| Group | Endpoints | Status |
| --- | --- | --- |
| Consumption | `/api/log/self`, `/stat`, `/filter-options`, `/export-tasks` | works |
| Account | `/api/user/self`, `/api/user/self/groups`, `/api/user/token` | works |
| Tokens | `/api/token/search`, `/api/token/`, `/api/token/batch`, `/:id/key`, `/:id/routes` | search works; mutations untested |
| Prices & models | `/api/pricing`, `/api/platform-models`, `/api/user/models` | works (`/api/pricing` is also readable **without** auth) |
| Marketplace | `/api/marketplace/pins`, `/unpin`, `/favorites`, `/price-notices`, `/peak-schedule`, `/my-blocks` | works |
| Marketplace probes | `/api/marketplace/model-detections` (needs `channel_id` + `model`), `/circuit-states/query`, `/self-tests/*` | parameterised; untested |
| Subscriptions | `/api/subscriptions`, `/auto-pool-preview` (needs `subscription_id`), `/fallback/bulk` | works |
| Commission | `/api/commission/summary`, `/records`, `/referrals`, `/withdraw*` | works (3 % ratio) |
| Support | `/api/support/categories`, `/tickets`, `/attachments/:id` | works |
| Async tasks | `/api/task/self` | works (empty) |
| Invoices | `/api/user/invoices`, `/config`, `/mark-read`, `/unread-count` | works (empty) |
| Credential pool | `/api/credential-pool` | not enabled (`credential_pool_allowed: false`) |
| Supplier | `/api/supplier/*` (apply, me, listings, earnings, settlements, withdraw, guarantee, probes) | requires the seller onboarding (`apply`) |
| Platform admin | `/api/channel/`, `/api/option/`, `/api/user/` (list), `/api/redemption/`, `/api/group/`, `/api/log/` (global) | **403 for this account** — `role: 1`, `permissions.admin: false` |

## Measured spend snapshot (2026-12-09 07:35 → 12-14 10:55 UTC)

3,768 requests, **$1.1274** total. Split with `scripts/a6api-logs.mjs`:

| Model | Requests | Spend | Share | Per call | Tokens in/out |
| --- | --- | --- | --- | --- | --- |
| `gpt-6.2-sol` | 334 | $0.7577 | 67.2 % | $0.00227 | 40.4 M / 141 k |
| `deepseek-v4.1-flash-1017` | 3,439 | $0.3704 | 32.9 % | $0.00011 | 167.2 M / 2.2 M |
| `gpt-6.3-astra` | 11 | $0.0006 | — | $0.00006 | 35 k / 112 |
| `gpt-6.1-sol` | 8 | $0.0002 | — | $0.00003 | 307 / 1.2 k |
| `gpt-6.1-terra` | 5 | $0.0001 | — | $0.00003 | 22 k / 96 |

The shape is the same as before, one tier up: spend is **input-dominated**. A
single `gpt-6.2-sol` call averaged 121 k prompt tokens against 0.4 k output, so
9× the spend of DeepSeek came from 24× fewer requests. DeepSeek carried 91 % of
the traffic for 33 % of the bill at $0.00011/call.

Cheapest levers, in order: keep agent loops on `deepseek-v4.1-flash-1214`
(now the cheap default — the 1017 id above was dropped from the whitelist
overnight 12-14 → 12-15); prefer Sol over Astra when a GPT is actually needed
(2.9× vs 4.1× DeepSeek per normalised token at the cheap tier); and stay out
of the ×2 peak windows for long-context work.

## Traps, in the order they bite

1. **`New-Api-User` is required** and must match the token's user; the error text
   distinguishes missing from mismatched, so read the `code`, not the message.
2. **The access token can die without warning.** One run lost it after ~40 rapid
   GETs; whether that is a rate guard or a regeneration is undetermined. Keep the
   probe rate low and be ready to reissue.
3. **`railway variable list --kv` prints every secret in clear.** Use `--json`
   and inspect keys and lengths instead.
4. **`quota` is not dollars.** Divide by 500000. The `/v1/dashboard/billing/*`
   endpoints use cents instead — the two units sit one call apart.
5. **Token ≠ account balance.** `unlimited_quota: false` means the token's
   `remain_quota` is the real ceiling.
6. **Peak pricing is Beijing-time weekday** 09–12 and 14–18, ×2.
7. **Image sizes are aspects.** Asking for 1792×1024 returns 2752×1536.
8. **Returned image URLs expire.** Fetch the bytes in the same call.

## Open questions

- Whether `/api/log/self/export` (POST) produces a usable CSV, and where the file
  can be downloaded from.
- Whether the dashboard token has a fixed TTL, and what the real rate limit is.
- Supplier-side endpoints (`/api/supplier/*`) stay unverified until an account
  actually applies as a seller.
- Which channel the marketplace routes to for each id, and when it reroutes: the
  per-row prices for one id have varied by ±10 % between channels, so the `cost`
  block in `opencode.jsonc` has to be re-measured rather than trusted.
- Whether the free token (`__a6api_free_token_only__`, `unlimited_quota: true`)
  authorises anything usable; it was left unprobed.
