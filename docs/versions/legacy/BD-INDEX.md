> 历史快照（截至 2026-12-28）。文中「当前」和操作流程均指当时，现行约定见[版本决策](../README.md)。

# BD 索引

> 当前生效的 BD 与历史时间线。**判断"这台容器应该跑什么版本"只看本文件**；细节去 `bd/BD-<nnn>.md`。

## 当前生效

| 项 | 值 |
| --- | --- |
| BD | [BD-010](bd/BD-010.md) |
| 冻结日期 | 2026-12-28 |
| 状态 | `current`（2026-12-28 部署 `ede70a37` 成功；OpenChamber 2.12.1，其余锁点保持；下游开发容器未同步） |

## 时间线

| BD | 冻结日期 | opencode | OpenChamber | magic-context | codegraph | playwright | 状态 | 下游开发容器同步 | 备注 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| [BD-001](bd/BD-001.md) | 2026-10-27 | 2.1.4 | 2.5.1 | 0.49.21 | —（当时未锁） | — | `superseded by BD-002` | ✅ 已同步 | 首次冻结：锁住容器当时实际在跑的组合 |
| [BD-001](bd/BD-001.md)（r1） | 2026-10-29 | 2.1.4 | 2.5.1 | 0.49.21 | **1.6.2** | — | `superseded by BD-002` | ✅ 已同步 | codegraph 从"未锁、每次启动跟随上游"改为精确锁定；`CODEGRAPH_UPGRADE` 默认改为 `0` |
| [BD-001](bd/BD-001.md)（r2） | 2026-10-29 | 2.1.4 | 2.5.1 | 0.49.21 | 1.6.2 | **1.64.1** | `superseded by BD-002` | ✅ 已同步 | 新增 `playwright`（L1）：CLI + library，不下载浏览器，只用 CDP 接管容器内 KasmVNC 的 Chromium |
| [BD-002](bd/BD-002.md) | 2026-11-03 | **2.2.5** | 2.5.3 | **0.49.34** | 1.6.2 | 1.64.1 | `superseded by BD-002 (r1)` | —（下游直接跳到 r2） | 首次按"证据判定、不看发布天数"的规则组合：两个 L0 各因一个未修重大 bug 取次新版本。已实际部署并验证运行正常 |
| [BD-002](bd/BD-002.md)（r1） | 2026-11-03 | 2.2.5 | **2.6.0** | 0.49.34 | 1.6.2 | 1.64.1 | `superseded by BD-002 (r2)` | —（下游直接跳到 r2） | owner 决定 OpenChamber 直接跟 latest：解除它的 Hold，两个未修回归改为"已知并接受"（#6131 问答表单、#6084 git 探测风暴） |
| [BD-002](bd/BD-002.md)（r2） | 2026-11-03 | 2.2.5 | **2.6.0（fork 构建）** | 0.49.34 | 1.6.2 | 1.64.1 | `superseded by BD-003` | ✅ 已同步（2026-11-04） |
| [BD-003](bd/BD-003.md) | 2026-11-09 | **2.2.6** | **2.7.0（fork 构建）** | **0.49.43** | 1.6.2 | **1.65.0** | `superseded by BD-003 (r1)` | ⏳ 待同步 | 一次跳到当时全部 latest：两个旧 Hold（#838、#6131）均解除；fork 补丁零冲突 rebase 到 v2.7.0 |
| [BD-003](bd/BD-003.md)（r1） | 2026-11-09 | 2.2.6 | **2.7.0（fork 构建，第 2 个补丁）** | 0.49.43 | 1.6.2 | 1.65.0 | `superseded by BD-004` | ⏳ R2 已上传（2.7.0 / `22ec02bd…`）；下游 `init.sh` 待改 | 版本矩阵不变，只换 fork 产物：新增 `fix(ui-blocks): write root last in the guidance and its examples`（3fdff97fc），tarball sha256 `22ec02bd…` |
| [BD-004](bd/BD-004.md) | 2026-11-09 | 2.2.6 | 2.7.0（fork 构建，第 2 个补丁） | 0.49.43 | 1.6.2 | 1.65.0 | `superseded by BD-005` | ✅ 已同步（2026-11-10，`0ca1796`） | 只新增 L1 工具 `@larksuite/cli@1.0.99`（L0 组合沿用 BD-003 r1）；读 docx/wiki 实测通过后才冻结，凭证目录软链到卷，重部署免重登 |
| [BD-005](bd/BD-005.md) | 2026-11-27 | 2.4.2 | 2.8.0（官方 npm） | 0.49.85 | 1.6.4 | 1.65.1 | `superseded by BD-006` | 未同步 | 移除 OpenChamber 自维护构建；同时升级 pnpm、KasmVNC 和 Bookworm digest。06:58 UTC 首发因 KasmVNC 资产名 404 失败，`981acd2` 修正后 07:0x 部署成功 |
| [BD-006](bd/BD-006.md) | 2026-12-01 | **2.4.3** | 2.8.0（官方 npm，保持） | **0.49.93** | **1.6.7** | 1.65.1 | `superseded by BD-006 (r1)` | 未同步 | magic-context 修掉 OpenCode 2.3/2.4 请求超窗、`MC-S06` 后每轮被拒、历史缩短后消息漏发、网关 413 后十分钟 `Aborted`；OpenChamber 因 #7706 留在 2.8.0 |
| [BD-006](bd/BD-006.md)（r1） | 2026-12-03 | 2.4.3 | 2.8.0（官方 npm，保持） | 0.49.93 | 1.6.7 | 1.65.1 | `superseded by BD-006 (r2)` | 待构建部署（代码已并入下游镜像源码 `7574851`） | 版本矩阵不变，新增**构建期 OpenChamber 提示词补丁**：把「工作方向必须原生 ui」改成交给 `decide` 选载体；三处字面量替换，幂等，上游改措辞时跳过并告警、不中断构建与启动 |
| [BD-006](bd/BD-006.md)（r2） | 2026-12-03 | 2.4.3 | 2.8.0（官方 npm，保持） | 0.49.93 | 1.6.7 | 1.65.1 | `superseded by BD-007` | 代码已并入下游镜像源码（`3aed4b3`），待构建部署 | 版本矩阵不变，新增 `/ctx-clean` 命令 + `ctx-flush` 辅助脚本：agent 标记后同一轮立即 flush，省掉手动 `/ctx-flush`；`/ctx-reduce` 保持原样（只标记），避免模型例行清理被强制 flush；r1 的提示词补丁继续生效 |
| [BD-007](bd/BD-007.md) | 2026-12-01 | 2.4.3 | 2.8.0（官方 npm，Hold） | 0.49.93 | 1.6.7 | 1.65.1 | `superseded by BD-008` | 未同步 | 浏览器层换成无头 Chrome for Testing（playwright 自带，`--headless=new`，CDP only），移除 KasmVNC / Debian chromium / fluxbox / X 依赖；人肉步骤改为截图或隧道 DevTools |
| [BD-008](bd/BD-008.md) | 2026-12-11 | 2.5.1 | 2.9.1（官方 npm，Hold 解除） | 0.49.132 | 1.6.7（latest） | 1.66.0（Chrome 160） | `superseded by BD-009` | 未同步 | 一次性升到最新：2.9.1 修掉 2.9.0 的发送滚动（#8219 行为）；MC 0.49.95→0.49.132 修网关 413 重试、instruction notice 累积、摘要/索引/重载卡全服务器会话；OpenCode 2.5.x 远程 MCP 跨目录共享连接；playwright 1.66 换 Chrome 160 |
| [BD-009](bd/BD-009.md) | 2026-12-24 | **2.6.7** | **2.11.2**（官方 npm） | **0.49.161** | 1.6.7 | **1.66.1**（Chromium 161） | `superseded by BD-010` | 未同步 | owner 决定直接取最新：opencode 2.6.7（2.6 代：子代理两层、Code Mode 更新、输出截断）；OpenChamber 2.11.2（2.10–2.11：长会话 OOM 修复、聊天交互、Leads/Squads 等；已知接受 #9275/#9417 等下一发布）；MC 0.49.133–0.49.161 修网关校准/中文规则/CJK 搜索/长会话卡顿与内存/尺寸拒绝恢复/流式检索/OpenCode 2.6 适配；playwright 1.66.1 换 Chromium 161 |
| [BD-010](bd/BD-010.md) | 2026-12-28 | 2.6.7（不变） | **2.12.1**（官方 npm，含 OpenCode 2.6.7 内置副本但外置优先） | 0.49.161（不变） | 1.6.7 | 1.66.1（Chromium 161） | `current` | 未同步 | owner 要求执行升级；OpenChamber 2.12.1 性能与会话切换/归档修复，2.12.0 含会话撤销、Waiting on you 等并内置 OpenCode 2.6.7；#9275/#9417/#9422 已由上游关闭；包体积 +194.7 MiB，运行时仍用 `/usr/bin/opencode` 2.6.7 |

> 「下游同步」= 同一组锁点已落到下游开发容器（顺序与核对项见[手册 §9](README.md)）。没打勾说明该 BD 只在 railway 生效，两个容器行为会不一致。

## 活跃 Hold（刻意不升级）

以下为**现网 BD-010** 的 Hold。

| 组件 | 暂缓 | 解除条件 |
| --- | --- | --- |
| pnpm | `12.30.1`：只服务飞书桥的 lockfile 安装，收益低于一次镜像验证 | 飞书桥 lockfile 需要新特性时 |
| lark-cli | `1.0.101`：文档创建/更新失败的报告尚未排除（[#2935](https://github.com/larksuite/cli/issues/2935)，问题在 1.0.100、1.0.101 未关）；凭证刷新也有待核对（[#2936](https://github.com/larksuite/cli/issues/2936)） | 新版在隔离授权下通过文档读写及暂时网络失败后的续期 |
| ttyd | `1.7.7`：可选 Web 终端存在崩溃报告（[#1546](https://github.com/tsl0922/ttyd/issues/1546)）；保留旧 pin 不等于断言旧版不受影响 | 官方稳定版修复并验证鉴权及终端连接 |

> **BD-009 已知并接受（历史）**：owner 审阅 issue 清单后决定直接取最新（2026-12-24）。OpenChamber 2.11.2 有两项待下一次发布修复：#9275（长会话 65+ 长回答每行重建重复解析 Markdown；main 已于 12-23 用 `41a0138e` 修复，2.11.2 不含）与 #9417（Web bundle 内联 yaml 2.8.2，CVE-2026-33532 中危；main `bun.lock` 已到 2.9.1，2.11.2 不含；现网 2.9.1 同样带旧 yaml）。另有 #9422（归档运行中的 ownWork 会话可丢结果，边缘路径）。OpenCode 2.6.7 的开放观察项见 [BD-009](bd/BD-009.md)。

> **BD-010 已知并接受**：[#9712](https://github.com/openchamber/openchamber/issues/9712)（2026-12-28 报告 2.12.0/2.12.1 未到 npm）与本次直接查 registry / `npm view` / 隔离安装成功的结果矛盾，部署前按构建流程确认。2.12.x 新开的边缘 issue（#9680 归档运行中会话仍在跑、#9709 /compact 排队消息 5 秒误报、#9700 切换草稿首次发送状态）与 2.12.1 **内置 OpenCode 2.6.7 副本**导致包体积增大到约 350.3 MiB 已记录在 [BD-010](bd/BD-010.md)；运行时仍通过 `OPENCODE_BINARY` 使用外置 `/usr/bin/opencode` 2.6.7。

OpenChamber 的 Hold（`2.8.1`/`2.8.2` 长跑后 `/health` 阻塞，[#7706](https://github.com/openchamber/openchamber/issues/7706)）在 BD-008 解除：2.9.1 的 libc 探测已带缓存，且 2.8.0 本身没有这段探测代码。

上一条（magic-context 停在 `0.49.34`、不升 `0.49.35`）已解除：其阻断项 [#838](https://github.com/cortexkit/magic-context/issues/838)（host fold 给无历史子会话写空摘要，OpenCode 2.2 每轮被 `Schema validation failed` 拒绝）于 2026-11-06 关闭，BD-003 直接取 `0.49.43`，并拿回 host fold 的长会话提速（25k 消息会话实测 1.3–2.0s → 0.33–0.49s/step）。[#834](https://github.com/cortexkit/magic-context/issues/834)（每 pass 复制全量历史 2–3 次）仍 open，但已不阻断升级。

> **BD-002 起接受的取舍**：OpenChamber 的侧栏 Tree/List 切换在 2.5.2 被上游**故意**移除（[#5669](https://github.com/openchamber/openchamber/issues/5669)），而 2.5.1 装不上 opencode 2.2，所以升级 opencode 就必须接受"works"式侧栏。BD-002 r1 起跑 2.6.0，它的自定义 sections（可按项目分组、可按 `kind=worktree` 过滤）就是这条取舍的替代方案；此外还有**钉住 worktree**与**按分支命名 worktree**。r2 起镜像装的是**本仓库 fork 的 2.6.0 构建**：2.6.0 源码 + `sidebarGroupRootWorktrees`（worktree 分组开关，默认开），因此不再依赖 sections 绕开混排。

> **r1 的取舍由谁定**：2.6.0 的两个未修回归（#6131、#6084）在 r0 时被写进 Hold；r1 由 owner 判断"BD 可回退、新 UI 值得"，解除 Hold 并改为"已知并接受"（记录在 `BD-002.md`）。这不是规则失效——规则仍是默认，override 必须落到 BD 文档里留痕。

## 观察项（下个 BD 必看）

| 组件 | 观察什么 |
| --- | --- |
| OpenChamber | 下一版是否确认 #9275/#9417/#9422 修复已包含并稳定；#9712 npm 发布问题是否关闭；#9680/#9709/#9700 等 2.12.x 新边缘问题是否修；2.12.x 内置 OpenCode 副本（包约 350.3 MiB，比 2.11.2 +194.7 MiB）对镜像/内存影响；默认 Web 路径是否仍保持 2.12.1 性能 |
| opencode | 2.6.7 开放项：#74811（undo 不停止子代理）、#74834（特定 provider 图片数超限分类）、#75673（DeepSeek V4.1 Flash 1214 的 1M 上下文报错待复现）、#75654（pairing code 进日志，本环境不用 pair）；2.6 的 SQLite forward-only 在回滚时的备份/恢复；2.6.x 本地插件 API 是否仍兼容 `sysinfo`/`session-search`/`image-gen`/`config-guard` |
| magic-context | #1124（长会话精确 token 计数卡主线程的剩余部分）、#1154（fail loudly / 子代理超阈值循环）；0.50 线何时出现；`ctx_search`/`ctx_expand` 在升级后的真实会话里抽查；`ctx-flush` 的 `session-owner`/`status-detail`/`flush` RPC |
| codegraph / playwright | codegraph 1.6.7 是否仍为 latest；playwright 1.66.1 的 Chromium 161（rev 1260）CDP/截图自检 |
| lark-cli / ttyd / pnpm | 三个 Hold 的解除条件是否满足（#2935/#2936、#1546、飞书桥 lockfile 需求） |
