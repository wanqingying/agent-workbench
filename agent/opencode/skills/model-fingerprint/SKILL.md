---
name: model-fingerprint
description: 测模型指纹、再测一次、核对渠道是否换模时，自动调用 OpenCode 已配置模型独立采样，用 Dubias 本地评分。也支持复评已有数字回答。全网趋势或榜单用 ModelDial。
---

在当前项目目录按平台运行：

- Windows：`pwsh -NoProfile -File "<技能绝对路径>/scripts/fp.ps1" 子命令`。连接本机 OpenChamber，端口取 `OPENCHAMBER_PORT`（默认 3000）。
- Linux / macOS：`sh "<技能绝对路径>/scripts/fp.sh" 子命令`。

首次缺少环境时运行 `setup`（联网安装 lmfpd 0.4.0，校验固定版本的 npm 数据包，存入 `$XDG_DATA_HOME/model-fingerprint`，默认 `~/.local/share/model-fingerprint`）。只允许离线操作时缺库就停止。评分不联网，不向检测网站发送回答。

### 自动采样

适用于本机 OpenCode V2 的 `opencode api`。`auto` 先检查服务是否提供无状态生成接口，并按本机 `$XDG_CONFIG_HOME/opencode`（默认 `~/.config/opencode`）核对基础模型列表。Windows 上若 OpenChamber 对 `/openapi.json` 返回 404，脚本会提示接口未验证并继续核对模型。该接口只使用服务基础配置，不能复现项目专属渠道、Agent 参数或聊天历史。仅在项目中可用的模型可用 `session` 复评已有回答。预检不验证上游凭据、配额或实际生成。

用户要求新测或再测时，默认目标为当前会话选择的模型。`auto --dry-run` 可只读核对渠道、型号、强度和计划次数。明确授权模型调用后执行 `auto`，默认一轮 3 题，`--count 1` 或 `--count 2` 可减量。授权不明确时一次确认目标和请求数；已授权直接完成，免转发题目。只问功能、要求离线或复评已有回答时不发生成请求。

指定其他配置用 `auto --model 'provider/model#variant'`，省略 `#variant` 使用该模型默认设置。每题通过 OpenCode 的 `/api/experimental/generate/text` 单独发送，只传模型和本题，复用已有凭据。结果描述该配置的新请求，不能追溯当前聊天实际由谁回答。仅当 OpenCode 明确返回本地模型、渠道或目录查找失败（404），脚本才复查配置并重发同一题一次。超时、上游错误或其他失败直接停止，报告错误类型和停止位置，不自行重跑或换渠道。

### 当前会话或已有回答

- 优先复用用户指定的原始回答。`session 306:173-42-297 322:247-83-16` 示例中，每组用题目要求的数量和回答前三个数定位。只读当前 OpenCode 会话最近 100 条消息，按纯数字回答匹配；不同配置分开评。不要把例子当作本次输入。
- 其他来源用 `score`，标准输入为 1–3 条 JSON 数组，例如 `[{"text":"原始回答","expected_count":306}]`。从数据文件读入，避免拼接不可信内容到命令。保留越界、重复和缺项，不补数。
- 仅当用户明确要测聊天上下文本身时，用 `prompts --count 3` 逐题请用户发回，直接按题作答，不用脚本生成数字。再用 `session` 评分，说明共享上下文的影响。

### 指定渠道

仅在用户授权对明确目标发起计费请求时使用 `live https://provider.example/v1 MODEL --api responses --effort medium --count 3`。按真实配置替换，协议可选 `responses`、`chat_completions`、`messages`，未指定强度可省略。每轮 1–3 道题；多轮按授权次数逐轮报告，失败不擅自重试。密钥仅通过私密工具注入 `FP_API_KEY`，核实域名与密钥对应，不写命令行或文件。需要专用请求头的渠道（如 OpenCode Go）改用已有回答评分。

### 解读

报告库版本、声明配置、有效组数、异常值、前三候选和原始分数。用 `raw_counts` 报原始数量和越界数，和 `expected_parsed` 的目标数量对照；`diagnostics` 只描述评分器取用的样本。

按 [Dubias 结果指南](https://lm.ikale.io/docs/results) 先看 `warnings`：

- `within_round_replay` 只比较本轮回答（未比对参考库原文）。重复或近似时先提示核查缓存；完全重合或 `anomalous_samples` 非空时不采信型号。`unscorable`、`not_model` 无结论，`partial` 仅供参考。
- 仅 `reference_calibrated` 且概率非空时报告库内校准概率。低于 75% 不认定具体型号。`exact_id_in_bank=false` 时先核对别名与库覆盖；库外模型也会匹配近邻。
- 单轮高分不一致先查相近版本。经授权用 `auto --rounds 2` 补两轮新题（6 次请求），或一次 `auto --rounds 3`（9 次）。固定同一配置，逐轮报告，不平均概率。三轮中至少两轮高置信指向同一其他型号才建议用同协议、同强度的官方渠道对照。行为相似度不能证明换模或能力降级。
