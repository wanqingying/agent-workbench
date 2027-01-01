# Windows 定制自动选择

从已安装技能目录操作，使用 Node 24、PowerShell 7。订阅刷新时 Verge 的脚本从「自动选择」取有效节点，向唯一引用它的 select 组末尾追加「自动选择-定制版」。保留原默认项。只支持独立、未编辑的默认订阅脚本。若结构不符，核对生成配置，勿覆盖用户自定义脚本。

1. `node scripts/core.mjs` 确认当前订阅。其他订阅从 `profiles.yaml` 只取名称和 UID。`node scripts/groups.mjs plan ID1 ID2`、`pwsh -NoProfile -File scripts/task.ps1 Plan` 预览。
2. 获准后 `node scripts/groups.mjs add ID1 ID2`，每个脚本旁保留 `.selector-original`。多订阅逐个写入，部分失败先重新 plan。Verge 下次重新应用该订阅才生成组。核对原选项、候选列表和当前选择。
3. `pwsh -NoProfile -File scripts/task.ps1 Install` 从安装清单的 `source.checkout/gocat` 用 Go 1.27.5+ 编译 Windows amd64 无窗口程序到 `%LOCALAPPDATA%\GoCat\gocat.exe`，参数为 `serve clash`，创建当前用户登录任务并立即启动。登录只启动一次，调度由 Go 常驻进程负责。规则模式选中定制版后，用 `node scripts/selector.mjs status` 查看接管条件和最近完成的探测，另查任务 Running、进程及原数据目录 `%LOCALAPPDATA%\ClashSelector\last-error.txt` 时间。每测完一个节点就写入，整轮完成后才选优。切回其他策略后下一次轮询停止探测，切换前还会复核订阅、组和当前节点。服务退出后保留最后选择。
4. 撤回：先切回原策略，运行 `pwsh -NoProfile -File scripts/task.ps1 Remove`，再 `node scripts/groups.mjs remove ID1 ID2`，重新应用订阅后确认组已消失。保留历史和备份。更新 Go 代码后需移除任务再安装以重新编译。

## 探测与历史

- 每 30 秒采样当前组的 TCP 443 连接，按过去 24 小时活跃的 5 分钟窗口数、再按新连接数排序。过滤常见遥测、内网名和重复站点（按域名后缀近似归并），取最多 3 个。会遗漏短连接。动态域名会经其他候选节点发起无凭据 HTTPS 探测；含私有域名的环境勿启用。固定目标为 a6api.vip、chatgpt.com、api.openai.com、models.opencode.ai、www.google.com。无历史先用 5 个，每轮全量时更新，各域名等权。
- 启动及每 2 小时全量，每 30 分钟前 6，每 5 分钟前 3，包含当前节点。每个节点测全部目标。调用 Mihomo delay，超时 5 秒，最多并发 2 个不同节点，全局随机错开 0.5–1 秒；吞吐超过 2 MiB/s 时降至单并发，启动间隔额外加 1.5 秒。只反映网络可达性。轮次不并发。
- 首次选优可直接切至本轮全通过且综合分更高的最佳候选。`node scripts/selector.mjs status` 展示最近一次决策排名和本轮成功数。至少 10 个节点的全量测试均失败的动态目标不参与本轮决策，最近 6 小时至少 10 个节点测试且从未成功的动态站点下次选取时跳过。固定目标不剔除。
- 最近 6 小时按 2 小时半衰期计分：成功率 45、P95 20、低于或等于 1.5 秒的比例 15、中位数 10、P95 与中位数之差 10。连续两轮领先 10 分且冷却满 10 分钟才正常切换。1 分钟内父组触发 3 次连接错误告警时，在当前轮结束后优先复测当前和备用，至少间隔 2 分钟。当前至少两个目标失败且备用全部成功才紧急切换，故障节点冷却 15 分钟。告警只作触发信号，应用内部 TLS 错误可能对内核不可见。
- `%LOCALAPPDATA%\ClashSelector\quality.sqlite` 以订阅 ID 区分：visits 保存域名窗口约 24 小时，probes 保存逐次耗时（毫秒，失败为 NULL）7 天，daily 保存 UTC 日汇总，events 保存接管和切换，后两者 30 天。时间戳为 Unix 毫秒，后台每小时清理；停用任务后不清理。无请求内容、路径和凭据。
