---
name: clash-verge
metadata:
  platforms: [windows]
description: Windows Clash Verge Rev / Mihomo 分流诊断和配置。查 TUN、节点、TLS 重置、直连与代理，管理定制自动选优、域名规则和撤回。仅查模型配置或 MCP 授权用 agent-environment。
---

# Clash Verge Rev（Windows）

用 Node 24，从技能目录运行下面的命令。默认只读。只问能否控制、异常原因或方案时，到预览为止。测试会向指定域名发起无凭据 HTTPS 探测；直连会暴露本地出口 IP。只测试用户范围内的公开服务。

定制自动选优、持续测速或历史统计见 [定制组](references/selector.md)。`node scripts/selector.mjs status` 只读。添加增强、注册任务和切换策略分别确认授权范围。

1. `node scripts/core.mjs` 获取进程、内核版本、当前订阅 `current`、规则文件、模式、TUN、生成文件里的 DNS 模式和策略组选项。不要展示完整配置、订阅链接或全量连接。切换订阅会改变生效规则，重新查当前 ID。
2. `node scripts/test.mjs --proxy "策略组或节点名" example.org`。名称取自上一步；省略 `--proxy 名称` 可只测 DIRECT 和当前路径。支持多个空格分隔的主机名。看三轮 `directMs` / `proxyMs` 和新 TLS 连接的 `actual.chains`、`rule`、`payload`。`null` 表示未证实。无法握手、DNS 不一致或需要排查应用错误时读[排障与接口依据](references/troubleshooting.md)。
3. 需要直连时运行 `node scripts/rules.mjs plan example.org`。确认订阅和新增清单；只加精确域名，失败域名保留原路径。`added` 为空也要验证实际出口。修改前确认授权覆盖当前订阅和热加载，避免影响当前模型通道。节点选择、模式、TUN、其他订阅和软件重启均独立处理。
4. 获准后 `node scripts/rules.mjs apply 当前订阅ID example.org`。脚本重新探测、备份增强规则、原子替换、热加载并核验。记录返回的 `backup`。再跑第 2 步，按原任务复测应用；不要为验证擅自发付费模型请求。汇报订阅范围、成功/失败域名、出口、备份和未验证项。
5. 获准撤回时 `node scripts/rules.mjs rollback 当前订阅ID 备份ID`，按最新添加的批次逆序撤回，再测实际出口。异常时先检查恢复结果；状态未知、订阅变化或格式不匹配时停止写入，按参考页核查。
