$ErrorActionPreference = 'Stop'
function Test-CDP {
    try {
        return [bool](Invoke-RestMethod 'http://127.0.0.1:9222/json/version' -TimeoutSec 2).webSocketDebuggerUrl
    } catch { return $false }
}
if (Test-CDP) { return }
$chrome = @("$env:ProgramFiles\Google\Chrome\Application\chrome.exe",
            "${env:ProgramFiles(x86)}\Google\Chrome\Application\chrome.exe",
            "$env:LOCALAPPDATA\Google\Chrome\Application\chrome.exe") |
    Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
if (!$chrome) { throw 'Install Google Chrome first.' }
$profileDir = Join-Path $env:LOCALAPPDATA 'chrome-debug'
if (Test-Path -LiteralPath 'E:\chrome-debug' -PathType Container) {
    $profileDir = 'E:\chrome-debug'
} elseif (!(Test-Path -LiteralPath $profileDir) -and (Test-Path -LiteralPath "$env:LOCALAPPDATA\AgentChrome")) {
    $profileDir = Join-Path $env:LOCALAPPDATA 'AgentChrome'
}
Start-Process -FilePath $chrome -ArgumentList @('--remote-debugging-address=127.0.0.1',
    '--remote-debugging-port=9222', "--user-data-dir=`"$profileDir`"")
foreach ($attempt in 1..15) {
    if (Test-CDP) { return }
    Start-Sleep -Seconds 1
}
throw 'Chrome CDP did not become ready on 127.0.0.1:9222.'
