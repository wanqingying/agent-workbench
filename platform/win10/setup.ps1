#Requires -Version 7.0
[CmdletBinding()]
param(
    [string]$RepoRoot = (Resolve-Path "$PSScriptRoot\..\..").Path,
    [string]$WorktreeRoot = 'E:\code\github\worktrees',
    [switch]$SkipGlobalPackages,
    [switch]$SkipLark,
    [switch]$CheckOnly
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\node-path.ps1"
foreach ($cmd in 'git','node','npm.cmd','python') { Get-Command $cmd -ErrorAction Stop | Out-Null }
if ([version](node -v).TrimStart('v') -lt [version]'24.14.0') { throw 'Node 24.14+ required' }
$pins = Import-PowerShellDataFile "$PSScriptRoot\versions.psd1"
$modules = node -p "require('fs').realpathSync(process.argv[1])" (npm.cmd root -g)
if ($LASTEXITCODE -or !$modules) { throw 'Cannot resolve npm root' }
if (!$CheckOnly -and !$SkipGlobalPackages) {
    foreach ($name in $pins.Keys) {
        if ($SkipLark -and $name -eq '@larksuite/cli') { continue }
        $manifest = "$modules\$name\package.json"
        if ((Test-Path $manifest) -and (Get-Content $manifest -Raw | ConvertFrom-Json).version -eq $pins[$name]) { continue }
        $flags = @()
        if ($name -in '@opencode/cli','@larksuite/cli') { $flags += "--allow-scripts=$name" }
        npm.cmd install -g @flags "$name@$($pins[$name])"
        if ($LASTEXITCODE) { throw "Install failed: $name" }
    }
    if (!(Test-Path "$HOME\.local\bin\windows-mcp.exe") -and (Get-Command uv -ErrorAction SilentlyContinue)) {
        uv tool install windows-mcp==0.8.5
        if ($LASTEXITCODE) { throw 'windows-mcp install failed' }
    }
}
$live = "$HOME\.config"
$stage = Join-Path $env:TEMP "opencode\win10-$([guid]::NewGuid())"
try {
    & "$PSScriptRoot\render.ps1" $stage $RepoRoot $live $WorktreeRoot $modules
    $cfg = Get-Content "$stage\opencode\opencode.jsonc" -Raw | ConvertFrom-Json -AsHashtable
    if ($cfg.worktree.directory -ne $WorktreeRoot -or $cfg.disabled_providers -contains $cfg.model.Split('/')[0]) {
        throw 'Invalid worktree or default provider'
    }
    $null = Get-Content "$stage\cortexkit\magic-context.jsonc" -Raw | ConvertFrom-Json -AsHashtable
    foreach ($script in 'skills\opencode-db\scripts\query.mjs','skills\deep-research\scripts\browse.mjs','lib\sysinfo.ts') {
        node --check "$stage\opencode\$script"
        if ($LASTEXITCODE) { throw "Invalid script: $script" }
    }
    & "$PSScriptRoot\sync.ps1" $stage $live -CheckOnly:$CheckOnly
} finally {
    if (Test-Path $stage) { Remove-Item -LiteralPath $stage -Recurse -Force }
}
if ($CheckOnly) { return }
$envFile = "$live\opencode\.env"
if (!(Test-Path $envFile)) {
    [IO.File]::WriteAllText($envFile, "EMBEDDING_API_KEY=`nA6API_API_KEY=`n")
}
# Keep existing user profiles intact. The launcher imports .env independently.
Write-Host 'Ready for pwsh -NoProfile -File platform\win10\verify.ps1'
