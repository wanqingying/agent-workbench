# Windows Chrome 与 Playwright

用用户可见的 Chrome，固定为 `127.0.0.1:9222`、`E:\chrome-debug`。先读 DOM，必要时截图。保持用户标签页、登录和窗口状态；禁止启动独立浏览器、导航现有标签或关闭用户窗口。

```powershell
Invoke-RestMethod http://127.0.0.1:9222/json/version | Select-Object Browser
node "$HOME\.config\opencode\skills\deep-research\scripts\browse.mjs" --check
```

连接失败时先核实 Chrome 是否在运行、端口和 profile 是否正确。仅在用户授权启动后，从仓库根目录执行 `pwsh -NoProfile -File platform\win10\start.ps1 -NoUi`。登录和验证码交给用户在窗口中完成。

读取网页用 `node "$HOME\.config\opencode\skills\deep-research\scripts\browse.mjs" $url --json`，需要登录时加 `--auth`。脚本在默认上下文中新建标签并在结束后关闭自己的标签。研究 Reddit 等动态页面时，记录最终 URL、登录条件和可复核范围。

交互测试把以下脚本存为临时 `.cjs` 文件，用 `node file.cjs $url` 执行。定位元素优先用 `getByRole` 和 `getByLabel`，用断言检查操作结果。只对测试标签设置路由、事件监听和截图。

```js
const { chromium } = require(require('node:path').join(require('node:path').dirname(process.execPath), 'node_modules/playwright'));
(async () => {
  const browser = await chromium.connectOverCDP('http://127.0.0.1:9222', {noDefaults:true, isLocal:true});
  try {
    const page = await browser.contexts()[0].newPage();
    try {
      await page.goto(process.argv[2], {waitUntil:'domcontentloaded'});
      console.log(await page.locator('body').innerText());
    } finally { await page.close(); }
  } finally { await browser.close(); } // 断开 CDP 连接
})();
```
