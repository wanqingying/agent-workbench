---
name: deep-research
description: 多来源调研、选型、综述、最新进展或评测对比，需要可核对的证据和结论时使用。Research and verify sources. 单个事实、简短定义或本地代码即可回答的问题跳过。
---

# 从问题到可复核的结论

先明确读者要作的决定、候选范围、时间窗口和可以推翻结论的证据。只要求分析时在临时目录整理，结果放在回复里；获准写报告时按指定位置或 `docs/research/<slug>-<日期>/` 交付。保持原始材料只读，避免把私密片段写入公开产物。

## 设定范围

短比较直接核对原文并给出处。标准报告按[提纲](references/outline-schema.md)写 `outline.json`：每题有可判定的验收条件、来源类别、时效与限制。先检查来源预算能覆盖关键问题。长任务说明时间和来源预算。争议大或高影响时专门找反证，必要时独立复核。仅在获准并行委派时参照[分工说明](references/subagent-briefs.md)；合并前由一处顺序写证据，避免并发编号冲突。

## 获取和判断

按[来源选择](references/source-routing.md)优先读原始论文、发布记录、适用版本官方文档或数据。搜索摘要用来定位原文。先试公开 API 或文本；确需渲染时从技能目录运行 `node scripts/browse.mjs --check`，再运行 `node scripts/browse.mjs <url>`。必要时设置 `PW_PKG` 为全局 `playwright/index.mjs` 的绝对路径。`--auth` 只标记访问方式，使用已有授权，容器没有用户可见窗口。

每项关键判断尽量用两个独立的高质量来源交叉核对。同一发布方的多页不重复算独立支持。单一官方来源可以说明自身契约，标注来源单一和外推限制。区分发布日期与抓取日期、公开与登录后证据、观察与推断。解释冲突的口径、版本或样本差异。达到验收条件即可停止；预算耗尽或连续两轮无新证据时列出空白。

## 登记与核验

下列命令从技能基目录运行，`<dir>` 为绝对输出目录。用 `node scripts/evidence.mjs <操作>`：

1. `init <dir>` 初始化，填好提纲。`append <dir> --stdin` 接收 JSON 对象或数组。每行记录 `node, claim, source_family, source_title, url, quote, tier, access, published, retrieved, load_bearing`。`access` 为 `public`、`render` 或 `authenticated`；未知发布日期留空。
2. `slice <dir> --node N1` 对照每项关键主张和原文。`verify <dir> --claim C001 --verdict supported` 仅用于确实支持的原文。其余按实际标 `partial`、`not_supported`、`superseded` 或 `unverifiable`。用 `edit <dir> --claim C001 '<JSON>'` 纠正或收窄主张，再检查；保留有意义的反证。
3. `stats <dir>` 检查覆盖；`render <dir> --gate` 生成引用编号。时效敏感时两者加 `--window YYYY-MM-DD`，记录旧资料仍适用的 `stale_reason`。没有有效分母时说明无法计分。脚本统计人工判定，不会替你核对网页。
4. 按[报告模板](references/report-template.md)写 `report.md`，以 `sources.json` 中的编号引用，用[质量检查](references/quality-checklist.md)复核。随附提纲、证据和编号映射。关键引用支持率低于 95% 或未判定时，补证、修正或明确报告未通过；不得通过剔除不利证据美化比例。

先给读者结论、依据和最大的未知，再给可重查的来源、覆盖范围、方法与限制。报告定量结果时提供分母和口径。
