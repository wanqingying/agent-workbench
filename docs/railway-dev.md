# Railway 开发机维护：debian-dev

2026-12-31 快照 · [开发机总览](dev-machine.md) · [Fly.io 分册](fly-dev.md)

## 生产入口和数据

`debian-dev / production` 是当前主工作区，运行时 V2。HTTP 域名指向 OpenChamber 3001，默认可信代理范围 `100.64.0.0/10`。私密输入卡异常时检查 HTTPS 转发头和可信代理配置。启动时执行完整工具检查，最后由 `tail -f /dev/null` 保持容器运行。飞书工作助手在这里维持事件长连接，不要在 Fly 再启动一份。

`/workspace` 实测文件系统约 46 GiB，已用 30 GiB，剩余 16 GiB。`.opencode` 约 6.8 GiB（会话、记忆、快照、浏览器等），`worktrees` 约 6.6 GiB。全盘 `node_modules` 与 `.venv` 约 14.34 GiB，已包含在各目录统计内。排除后约 16 GiB 只是传输估算，不能直接据此删目录。保留本地未提交修改、仓库主目录与关联工作树。

## 维护与发布

- 在容器内用 `df -h /workspace`、`du -xhd1 /workspace` 检查容量；检查 `git status -sb`、部署来源和目标分支。`/root` 和 `/tmp` 不可靠，重部署前把必要数据保存到卷。
- 先看 [CLI 手册](../agent/docs/railway-cli.md)，用 `railway status` 确认项目、环境、服务。获准发布后仅在预期检出目录执行 `railway up`，核对 `.railwayignore` 是否包含所需脚本和配置。已有卷不会自动接管新配置，另按 [README](../README.md) 预览并应用。不要把测试分支顺手发到生产。
- 核对部署日志、域名登录、OpenCode 会话、工作树、浏览器和飞书事件。若服务缺失，比较运行镜像 `/scripts/` 与仓库 `platforms/docker/`；环境变量开启并不保证镜像已经包含脚本。
- 个人知识服务启用时检查 `curl -fsS http://127.0.0.1:4100/health` 和 `$XDG_DATA_HOME/memory-supervisor.log`。检查镜像内 `/scripts/start-memory-service.sh` 与卷上的服务二进制。更新服务仓库后须单独构建并验证。
- 回退先核实目标镜像与卷上数据库版本；涉及 OpenCode 数据库升级时，需配套恢复升级前的一致性备份。不要直接覆盖在线数据库。

### 故障处置与恢复

1. **502 或健康检查失败**：先查构建和部署日志，再确认 `ss -lnt` 有 `0.0.0.0:3001` 和本地 4096。用 `curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:3001/` 区分应用未启动与边缘路由错误。若启用 [HTTP 健康检查](https://docs.railway.com/deployments/healthchecks)，端口应与监听端口一致，路径应返回 2xx；不要为了过检取消工作台鉴权。
2. **版本回退**：按[部署操作说明](https://docs.railway.com/deployments/deployment-actions)，在 Deployments 找到之前成功的版本，确认保留期内有 Rollback。它会恢复镜像和自定义变量，先核对期间轮换的密钥，回退后复查授权。卷数据单独处理。
3. **数据损坏或误删**：停止写入，记录故障时间和当前卷 ID。在服务 Backups 页检查手动、日、周、月备份及最近成功时间。优先[恢复到新服务](https://docs.railway.com/volumes/backups)并隔离公网和飞书。原位恢复时先检查待发布变更，新卷应挂在 `/workspace`，原卷会卸载保留。验收前不要删除原卷。
4. **容量或费用突增**：对照[监控](https://docs.railway.com/observability/metrics)、[卷使用](https://docs.railway.com/volumes)及[费用控制](https://docs.railway.com/pricing/cost-control)核实增长发生的时段。先查构建、下载和备份任务，扩大卷、调整资源限制或设置硬上限前评估费用与停机风险。

发布参考：[railway up](https://docs.railway.com/cli/up) · [环境变量](https://docs.railway.com/variables) · [待发布变更](https://docs.railway.com/deployments/staged-changes)。

## 为什么开了 Serverless 仍常驻

[Railway Serverless](https://docs.railway.com/deployments/serverless) 按最后一个出站包判断，连续约 5 分钟无包才满足条件，周期检查下通常需 5～10 分钟。私网流量也算。当前 `sleepApplication=true`；实调 `deploymentSleep` 返回 `Putting a deployment to sleep is only supported on the VM runtime`。该结论限定现有 V2 部署。

260 秒 TCP 采样观察到：飞书助手约 30 秒、OpenChamber 外连约 30 秒、OpenCode 部分连接 15～120 秒、Chrome 约 45 秒。采样时有活跃会话，未覆盖 UDP；OpenChamber 外连用途没有最终确认。排查时先关客户端，在容器内以 `ss -ntpi` 对照进程与发送计数，最后从控制面观察，不要用持续访问域名的方式测试休眠。

## 资源与费用

用 `/sys/fs/cgroup/` 下的 `memory.current`、`memory.stat`、`memory.swap.max`、`memory.swap.current`、`memory.events` 看容器限制与 OOM。当前 swap 上限为 0，没有自行启用权限，宿主机的 swap 总量不代表容器可用。文件缓存也会影响费用；调低上限前先量真实任务峰值。进程创建失败时对照 `pids.current` 和 `pids.max`，确认 PID 1 仍为 `tini -s`。

12 月用量折算：内存 $55.95，出站 $25.56，存储 $5.19，CPU $3.95（分项四舍五入）。剔除一次性出站后的比较见总览。核账要区分自然月、工作区账期和套餐最低消费。

[标准容器公开单价](https://docs.railway.com/pricing/plans)：内存 $10/GB·月、CPU $20/vCPU·月、出站 $0.05/GB、卷 $0.15/GB·月。Pro 的 $20 包含对应资源用量，不能在已超过最低消费的资源费上再加 $20。

计量细节来自 [Railway 员工答复](https://station.railway.com/questions/postgres-memory-stays-high-after-restart-ea405100)（`memory.current` 加 swap，约 30 秒采样）和 [Swap 限制讨论](https://station.railway.com/questions/hobby-service-feasibility-for-an-isolate-6c2e5bad)，属于社区说明；计费以当期账单为准。相关手册：[工作树](../agent/docs/worktrees.md) · [浏览器自检](../agent/docs/browser-self-check.md)。

## 容器环境变量
| 变量 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `PASSWORD` | 否 | — | 仅用于可选的 ttyd 网页终端认证 |
| `USERNAME` | 否 | `root` | ttyd 网页终端的登录用户名 |
| `TTYD_PORT` | 否 | — | 设置后启动 ttyd 网页终端，监听该端口 |
| `OPENCODE_PORT` | 否 | `4096` | opencode serve 监听端口（由 OpenChamber 托管启动） |
| `MEMORY_SERVICE_ENABLE` | 否 | `0` | `1` 启用个人知识服务守护进程 |
| `MEMORY_SERVICE_ROOT` | 否 | `/workspace/personal-knowledge-memory` | 持久卷上已构建的服务项目 |
| `OPENCODE_SERVER_USERNAME` | 否 | `opencode` | opencode HTTP basic auth 用户名 |
| `OPENCODE_SERVER_PASSWORD` | 是 | 部署时注入 | 使用独立随机值，切勿公开内部端口 |
| `OPENCHAMBER_PORT` | 否 | `3001` | OpenChamber Web UI 监听端口 |
| `OPENCHAMBER_UI_PASSWORD` | 否 | `$OPENCODE_SERVER_PASSWORD` | OpenChamber Web UI 密码（缺省回退 opencode 密码） |
| `GIT_USER_NAME` | 否 | — | git 全局身份（`git commit` 署名用），启动时写入卷上 git config |
| `GIT_USER_EMAIL` | 否 | — | git 全局邮箱（`git commit` 署名用），启动时写入卷上 git config |
| `GITHUB_TOKEN` | 否 | — | GitHub PAT，写入卷上 git credential store，HTTPS clone/push 免交互 |
| `GITHUB_HOST` | 否 | `github.com` | 配合 `GITHUB_TOKEN` 使用（如企业版 GitHub 自定义域名） |
| `DOPPLER_TOKEN` | 否 | — | Doppler Service/Personal token，启动时自动 `doppler configure set` |
| `NEON_API_KEY` | 否 | — | Neon CLI（neonctl）原生认证，无需登录步骤 |
| `EMBEDDING_API_KEY` | 否 | — | magic-context embedding（text-embedding-3-small）API key |
| `COMMANDCODE_API_KEY` | 否 | — | 启用 Command Code 时使用 |
| `OPENCHAMBER_TRUSTED_PROXIES` | 否 | `100.64.0.0/10` | Railway 服务显式设置，兼容未内置此默认值的旧镜像。仅信任边缘代理转发的 HTTPS。 |
| `ANTHROPIC_API_KEY` | 否 | — | 如需调用 Claude 系列模型时设置；也可在容器内 `opencode auth login` 替代 |

> 说明：`XDG_DATA_HOME`/`XDG_CONFIG_HOME` 固定指向 `/workspace/.opencode/*`，将 opencode 与 magic-context 状态持久化到挂载卷；`OPENCHAMBER_DATA_DIR` 固定指向 `/workspace/.opencode/config/openchamber`，将 OpenChamber 自身的设置（`settings.json`/`preferences.json`）、项目配置、主题、托管 chats 同样持久化（OpenChamber 默认写在会被清空的 `/root/.config/openchamber`，且不读取 `XDG_CONFIG_HOME`）。entrypoint 会把 `~/.config/openchamber` 软链到该目录，使少数硬编码默认路径的辅助写入（托管进程记录、遥测 install id）也一并持久化。请为项目挂载 **Railway Volume** 到 `/workspace`。

密钥卡提示「请通过 HTTPS 或中继发送」时，在已登录的同一 HTTPS 域名打开 `/api/openchamber/secret/connection`，确认 `canSendValues` 为 `true`。若为 `false`，检查监听 3001 的进程是否收到上述变量。仅重启旧部署可能沿用旧变量；更新服务变量后须让新进程加载。不要将可信代理扩大到全部地址。
