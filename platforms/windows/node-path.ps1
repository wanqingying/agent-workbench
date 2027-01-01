# Login shortcuts use -NoProfile, so fnm may not have selected Node yet.
if (!(Get-Command node.exe -ErrorAction SilentlyContinue) -and (Get-Command fnm.exe -ErrorAction SilentlyContinue)) {
    fnm.exe env --shell powershell | Out-String | Invoke-Expression
}
