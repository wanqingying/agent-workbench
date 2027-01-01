# Fly.io 开发机维护：qingying-dev

2026-12-31 快照 · [开发机总览](dev-machine.md) · [Railway 分册](railway-dev.md) · [工作台](https://qingying-dev.fly.dev/) · [控制台](https://fly.io/apps/qingying-dev)

## 部署与访问

`qingying-dev` 使用一台 iad Machine，默认 4 个共享 vCPU、4 GiB 内存和 4 GiB swap。
2027-01-01 核对时，加密卷为 15 GB，挂载到 `/workspace`。
[Free 计划](https://docs.fly.io/about/free-plan)单卷上限 5 GB；使用未绑卡的 $1 初始额度时，连续运行 5 分钟会被强制停止，即使任务仍在执行。绑卡可解除该连续运行限制，更大卷还需选择允许相应容量的套餐。当前账户状态以控制台为准。这里没有 Railway 的工作区副本。

使用 Fly Launch + Dockerfile + [fly.toml](../fly.toml)，检查 `.dockerignore`，确保未将本地资料发往远程构建器。发布前用 `fly auth whoami`、`fly status -a qingying-dev`、`fly volumes list -a qingying-dev` 核对账户、机器和卷。获准后使用 `fly deploy -a qingying-dev --remote-only --ha=false --build-arg ENVIRONMENT_REVISION="$(git rev-parse HEAD)"` 更新单机。更新可能中断任务；回退可用同一命令追加 `--image <已核验的旧镜像引用>`，同时核对配置和数据库兼容性。

Fly Proxy 强制 HTTPS，转发到 3001，可信代理 `172.16.0.0/12`。`LWA_ENABLE=0`、`MEMORY_SERVICE_ENABLE=0`。每 10 秒检查 `GET /`，启动宽限 60 秒。
保留独立的 `OPENCHAMBER_UI_PASSWORD` 和随机 `OPENCODE_SERVER_PASSWORD`。
可在两个密码都已注入时，在机器内执行 `python3 -I /opt/environment/platforms/fly/access.py save`，将其另存到配置根下的 `secrets/fly-access.json`（明文 600，已有文件拒绝覆盖）。确认卷和加载入口可用后才可移除对应平台变量。新卷或回退旧镜像前必须重新提供两项密码。Fly Secrets 只保留 `BW_CID`、`BW_SC` 时，通过原密码进入界面登录 Go，或从 SSH 执行 [agent-env init](bitwarden.md)，重启后加载。飞书告警、知识库须另行补充专属凭据。
Fly 禁用飞书长连接，避免与 Railway 竞争。私聊告警通过 HTTP 发送，使用
Fly Secrets `FLY_ALERT_APP_ID`、`FLY_ALERT_APP_SECRET`、`FLY_ALERT_OPEN_ID`。
入口脚本只向监控程序导出这三项；同机 root 仍有权限读取，不能当作权限隔离。
此配置不迁移任何旧数据。

Fly 每次唤醒直接使用构建时已检查的工具，关键命令缺失时才执行安装修复。
如需执行完整工具检查，可在机器上运行 `/scripts/install-tools.sh`。
Railway 仍执行完整启动检查。

## 个人知识库

Fly 继承[公共配置](../agent/opencode/opencode.jsonc)的 `knowledge`，连接 Railway 的 HTTPS MCP。`qingying-dev` 使用知识库 `scripts/device.py` 签发的 `fly-qingying-dev-bw` 设备令牌。在该机器执行 `agent-env init MEMORY_DEVICE_TOKEN`，轮换后执行 `agent-env sync MEMORY_DEVICE_TOKEN`。重启后用 `opencode mcp list` 核对 `knowledge`。不要复用中心主机令牌。

用 `opencode mcp list` 确认 `knowledge` 已连接，再调用 `knowledge` 的 `memory_search` 验证。远程提交需提供完整原话，中心服务无法读取 Fly 本机会话。撤销前在中心主机核实设备名；以上设备对应 `python3 scripts/device.py revoke fly-qingying-dev-bw`。

## 自动关机与保活

`auto_start_machines=true`、`auto_stop_machines="off"`、`min_machines_running=0`。Fly Proxy 只负责唤醒。[监控程序](../platforms/fly/fly_idle.py)约每 3 秒检查一次，到期同步磁盘、复查并正常退出。
`on-failure` 不重启正常退出的机器。将 `FLY_IDLE_SECONDS`
设为 `0` 再部署可禁用；临时保活用 `touch /workspace/.keep-awake`，
取消时删除该标记。标记跨重启保留。

### 动态计时

- `FLY_IDLE_SECONDS=300`：普通空闲 5 分钟。登录网页上报输入、点击、滚动和焦点变化；
  无操作页面到期跳转到静态暂停页，点击恢复连接。暂停页不轮询。未保存的表单、终端状态可能丢失。
- `FLY_WAITING_SECONDS=900`、`FLY_WAITING_ALERT_SECONDS=600`：默认位置和检测到的忙碌目录
  通过本地 `/api/form` 和 `/api/permission/request` 检查。等待 10 分钟提醒，空闲 15 分钟后可关机。
  忙碌会话、压缩、排队消息和未结束作业优先保活，包括仅在内存里的运行中审批。不会自动批准。
- `FLY_DB_ERROR_SECONDS=900`：SQLite 读取异常满 30 秒告警。其他活动仍会清零计时；
  仅在持续异常且其他信号空闲 15 分钟、告警尝试后至少 60 秒才允许关机。此时可能中断 AI 任务。
  告警发送失败重试一次，最后状态写入 `/workspace/.fly-idle.json`；网页显示最近记录。
- SSH 连接本身不保活。交互式 Shell 采样 CPU 和读写变化；有监听端口的 Vite、Next、
  webpack-dev-server、Python http.server 及已识别的启动器按负载判断。
  极低负载开发服务可能被关闭。其他命令、未知进程、CDP 连接、非数据库探测异常仍保活。

升级 OpenCode 2.6.7 后复核 SQLite 和待办接口；升级 OpenChamber 2.12.1 后复核
`platforms/fly/fly_web.py` 的 `bundle.js` 锚点、鉴权和静态页面。日志看 `fly logs -a qingying-dev`
中的 `[fly-idle]`。关机后本机定时任务不会自行唤醒。试用平台的强制停机优先于所有保活规则。

验证：`python3 -B -m unittest discover -s tests -p test_fly_idle.py`。
线上验收核对活跃任务保活、闲置网页暂停、退出事件和下一次 HTTPS 请求唤醒。

## 发布、备份与恢复

1. **发布前**：检查已有 Machine、卷 ID、区域、镜像和任务。执行 `fly config validate -c fly.toml` 和上面的单元测试。核对 `fly secrets list -a qingying-dev` 的名称，不打印值。按 [Secrets 说明](https://docs.fly.io/apps/secrets)，更新可能重启机器，使用 `--stage` 时后续启动或更新才会取新值。严禁把密钥写入命令历史。
2. **备份**：确保工作区停止写入后，按[快照手册](https://docs.fly.io/volumes/snapshots)用 `fly volumes snapshots create <卷ID> -a qingying-dev`，再用 `fly volumes snapshots list <卷ID> -a qingying-dev` 确认创建完成并记录 ID。默认每日快照、保留 5 天，检查实际策略；关键数据另存独立加密备份。
3. **发布后**：按 [deploy 参数](https://docs.fly.io/flyctl/cmd/fly_deploy)确认更新目标仅一台。核对 [健康检查](https://docs.fly.io/reference/health-checks)、HTTPS 登录保护、`/workspace` 挂载与原文件、`swapon --show` 和 `[fly-idle]` 日志。不能只凭部署命令退出码判定成功。
4. **数据恢复**：获准后用 `fly volumes create <恢复卷名> --snapshot-id <快照ID> -s <容量GB> -r iad -a qingying-dev` 建等大或更大的新卷，会产生费用。新卷不会自动替换生产卷。先用隔离机器挂载验证，再安排停写、切换挂载和复查；保留旧卷与镜像，失败时切回匹配组合。切换前后的新增文件需单独核对。

## 排障与验证记录

- **是否关机**：先查 `fly status -a qingying-dev` 和 `fly logs -a qingying-dev --no-tail`，不要先打开工作台。`Stopped` 表示内存释放、计算停费，卷和停机根盘仍可能收费。需要手动操作时从 status 获取当前 ID，用 `fly machine start <ID> -a qingying-dev`；手动 `stop` 会绕过任务保护，需先确认无人使用。
- **一直运行**：看 `[fly-idle]` 的原因、保活文件、未知进程、CDP、待办和数据库告警。网页暂停仅代表客户端断开，后台任务仍可运行。正常退出后又出现 Fly Proxy 启动事件，检查客户端重连和外部探测。曾观察到停机 5 秒后唤醒，日志无法确定访问者。
- **唤醒慢或 502**：检查 `fly checks list -a qingying-dev` 和启动日志。停机过程中请求曾出现一次 502。正常停机后 HTTPS、WebSocket 均验证可唤醒，卷数据保留。完整应用冷启动单次对比 38.7 → 8.1 秒，改 4 GB 后一次 6.4 秒，不能视为时延保证。
- **内存不足**：在已启动的机器上看 `free -h`、`swapon --show`、`vmstat 1` 和 OOM 日志。此前 8 GB 空载机用 `MemTotal - MemAvailable` 观察到约 1.12 GiB，尚不能代表迁移后的真实负载。
- **验证范围**：旧 60 秒规则线上测过 SSH 作业跨阈值、退出码 0 和唤醒。动态规则已核对线上 300 秒计时；网页提醒、暂停和恢复在隔离浏览器验证，飞书测试私聊接口成功。15 分钟规则只做了模拟，仍需解除试用限制后验证真实长任务和审批。

参考：[应用自行退出](https://docs.fly.io/launch/autostop-autostart) · [Fly Proxy 启停](https://docs.fly.io/reference/fly-proxy-autostop-autostart) · [重启策略](https://docs.fly.io/machines/guides-examples/machine-restart-policy) · [机器配置](https://docs.fly.io/reference/configuration) · [监控指标](https://docs.fly.io/monitoring/metrics) · [卷](https://docs.fly.io/volumes/overview) · [费用](https://docs.fly.io/about/pricing)。
