---
name: playwright-cli
description: 用浏览器操作网页、截图、复现交互或编写 Playwright 测试。接入现有 CDP 浏览器并使用独立标签。普通静态页面读取优先文本获取。
allowed-tools: Bash(playwright-cli:*) Bash(pw:*) Bash(playwright.cmd cli:*) Bash(npx playwright:*) Bash(npx --no-install playwright:*)
---

# 在共享浏览器中验证用户路径

容器用 `pw`，无头窗口对用户不可见。macOS 用 `playwright cli`、Windows 用 `playwright.cmd cli`。下文以 `pw` 为例。查看用户已打开的页面、需要限制标签输出或在 Windows 执行脚本时，连接前先看[共享浏览器与 PowerShell 补充](shared-browser.md)。

1. 复用已有连接。桌面端首次连接时确认专用浏览器已启动，再用 `pw --raw attach --cdp=http://127.0.0.1:9222`。连接异常按环境手册 `browser-self-check.md`、`interactive-browser.md` 排查。需要导航时用 `pw tab-new <URL>` 开自己的标签页。`open` 会导航当前页。共享会话保留其他标签、登录状态和浏览器进程。
2. `pw snapshot` 找控件，依据当前快照执行 `pw click <ref>`、`pw fill <ref> <值>` 等。页面变化后重新定位；并行任务可能切换活动标签，提交、删除、上传或关闭前再次核对标签、目标与授权。私密输入走宿主安全入口，避免把凭据写入参数、快照或日志。
3. 以可见内容、重新读取的状态或下载文件验证结果。写入超时先核对是否生效。必要时用 `pw screenshot` 留下脱敏证据。结束时 `pw tab-list` 确认归属，`pw tab-close <编号>` 仅关闭本次临时标签。

脚本接入用 `chromium.connectOverCDP(endpoint, { noDefaults: true, isLocal: true })`，在默认上下文新建页面。按需查[命令示例](commands.md)、[元素属性](references/element-attributes.md)、[执行代码](references/running-code.md)。独立测试浏览器可查[会话](references/session-management.md)、[存储](references/storage-state.md)、[模拟请求](references/request-mocking.md)。生成和维护测试看[生成](references/test-generation.md)、[测试](references/playwright-tests.md)，采证看[跟踪](references/tracing.md)、[视频](references/video-recording.md)、[PR 附件](references/pr-attachments.md)。示例里的初始化、重置和关闭整组会话仅限隔离环境。
