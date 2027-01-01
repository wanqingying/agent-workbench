# 判读与恢复

## 网络与应用

- `test.mjs` 用 `/proxies/{name}/delay` 测 `https://域名/`，单位毫秒，内核超时 8 秒。HTTP 错误响应也可能有延迟值。避免 `/group/{name}/delay`，它会清除自动组固定选择。测速会更新内核延迟记录。
- 同时核对 `/dns/query` 的 A 记录和当前规则下 Node 新建的 TLS 连接。用主机、源端口和目标端口关联 `/connections`。没有对应记录时可能未经过 TUN，不能据此宣称直连。Fake-IP 是虚拟地址。解析差异也可能是 CDN 调度，不能单凭地址不同判定污染。
- 多服务同期重置时按同一时区对齐应用时间、内核日志和探测耗时。若直连正常且代理间歇失败，再比较指定节点；固定秒数本身无法定位故障段。TLS 成功后分别检查 WebSocket、SSE、HTTP 状态及授权。401/403、`needs_auth` 需单独查。探测不验证模型生成、地区可用性或业务路径。

## 写入范围

实测布局：Windows Verge Rev 2.6.0、Mihomo v1.19.35。`%APPDATA%\io.github.clash-verge-rev.clash-verge-rev` 下 `profiles.yaml` 的 `current` → 对应条目 `option.rules` → `type: rules` 的 `file`。仅改 `profiles` 下对应增强文件的 `prepend`，保留后置、删除和其他条目。订阅更新可保留，切换订阅不继承。生成的 `clash-verge.yaml` 只作内存重载输入，可能含密钥，勿输出或上传。

只支持唯一生产管道、规则模式和 TUN、标准块式模板与简单规则列表。脚本核对运行规则及关键设置，用实际管道替代生成文件中的 sidecar 管道，`PUT /configs?force=false` 提交完整内存配置。热加载仍可能重建连接、重选自动节点；避免并发编辑、更新订阅或存在临时运行覆盖时操作。自定义脚本、复杂规则、便携目录、缓存漂移或共享增强文件应先停下，按官网「编辑规则」核对，不直接改订阅源或开放控制端口。

## 部分成功与恢复

备份在配置目录 `skill-rule-backups/<ID>.json`，只含本次增强文件原文和批次信息。写入后若新连接未命中预期，脚本尝试恢复原文和原运行规则。若控制请求超时、进程中断或报告恢复未知，先核对当前订阅、增强文件、`/rules` 和新连接。仅在没有后续编辑且相同订阅时使用对应添加批次的 rollback。若仅磁盘或仅内核生效，先确认差异再决定恢复，勿盲目重复 PUT。Verge 重新生成缓存后若撤回触发缓存差异，待客户端重新生成并核对后再写。

## 一手资料

- [Verge Rev 订阅管理](https://www.clashverge.dev/guide/profile.html)、[编辑规则与前置优先级](https://www.clashverge.dev/guide/rules.html)。文件布局来自本机观测，官网描述的是界面行为。
- [Clash 控制接口](https://clash.wiki/runtime/external-controller.html)；Verge Rev 的实际内核以 [Mihomo API](https://wiki.metacubex.one/api/)、[Windows 管道](https://wiki.metacubex.one/config/general/)、[规则顺序](https://wiki.metacubex.one/config/rules/)为准。
- [Mihomo 重载实现](https://github.com/MetaCubeX/mihomo/blob/Meta/hub/route/configs.go)和[延迟测试实现](https://github.com/MetaCubeX/mihomo/blob/Meta/hub/route/proxies.go)。上游分支会变动，升级后核对实际响应。
