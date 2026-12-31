# Non-interactive PowerShell may start without the fnm profile hook.
if (-not (Get-Command node.exe -ErrorAction SilentlyContinue) -and (Get-Command fnm.exe -ErrorAction SilentlyContinue)) {
    fnm env --shell powershell | Out-String | Invoke-Expression
}
