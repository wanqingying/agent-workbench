# 共享浏览器与 PowerShell 补充

## 只查看用户指定的标签

已有连接就复用。`attach` 或 `tab-list` 的完整输出可能包含无关页面标题、账号和带参数的网址。`--raw tab-list` 仍会列出所有标签。需要列举标签时，在本机筛选后再返回结果，例如 PowerShell 用 `playwright.cmd cli --raw tab-list | Select-String -SimpleMatch 'example.com/items'`，网址含敏感参数时改用下方脚本只返回目标字段。

用 `pw --raw run-code --filename=read-tab.js` 在当前上下文查找目标，直接读取匹配的 `Page`，无需切换活动标签。将下面的域名、路径和选择器换成任务目标。无匹配时检查连接、上下文和网址；多个匹配时按业务标识或标题缩小范围。不要默认取第一项。

```js
async page => {
  const tabs = page.context().pages().filter(p => {
    const url = new URL(p.url());
    return url.origin === "https://example.com" && url.pathname === "/items";
  });
  if (tabs.length !== 1) throw Error(`Matched ${tabs.length} tabs`);
  return (await tabs[0].locator("main").innerText()).slice(0, 800);
}
```

`--raw` 省略 CLI 附加信息，脚本返回的数据仍会显示。优先选取需要的字段。多次调用间页面可能跳转、标签编号可能变化；写入前重新核对页面和对象。用户原有标签保持打开。

## Windows：引号丢失或中文乱码

PowerShell 经 `.cmd` 传递内联 JavaScript 时，嵌套双引号可能丢失，导致 `SyntaxError`。用 UTF-8 脚本文件传参。若中文出现 `�` 或问号，先以 UTF-8 解码进程输出并重读原页面。下面是 PowerShell 7 示例，把上面的函数放入单引号 here-string 即可替换示例代码。

```powershell
$file = Join-Path $env:TEMP "pw-$([guid]::NewGuid()).js"
$old = [Console]::OutputEncoding
try {
  [Console]::OutputEncoding = [Text.UTF8Encoding]::new()
  @'
async page => "中文与双引号"
'@ | Set-Content -LiteralPath $file -Encoding utf8NoBOM
  playwright.cmd cli --raw run-code --filename="$file"
  if ($LASTEXITCODE) { throw "Playwright CLI failed: $LASTEXITCODE" }
} finally {
  [Console]::OutputEncoding = $old
  Remove-Item -LiteralPath $file -ErrorAction SilentlyContinue
}
```

应只看到 `"中文与双引号"`。示例仅调整当前调用期间的输出编码。不要把凭据放入脚本或命令行。
