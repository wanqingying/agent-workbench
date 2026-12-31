param($Stage, $ConfigHome, [switch]$CheckOnly)
$ErrorActionPreference = 'Stop'
$retired = 'opencode\skills\answer-me-with-html','opencode\skills\decide','opencode\skills\modeldial',
    'opencode\plugins\session-search','opencode\plugins\bitwarden','opencode\skills\playwright-cli\references',
    'opencode\lib\sysinfo.js','opencode\lib\session-search.js','opencode\lib\session-search.test.js',
    'opencode\skills\model-fingerprint\scripts\fp.sh'
$backup = Join-Path $ConfigHome ("retired-bd010\" + [guid]::NewGuid())
$pending = @()
foreach ($rel in $retired) {
    if (!(Test-Path -LiteralPath "$ConfigHome\$rel") -or (Test-Path -LiteralPath "$Stage\$rel")) { continue }
    $pending += $rel
    if ($CheckOnly) { continue }
    New-Item -ItemType Directory -Force -Path (Split-Path "$backup\$rel") | Out-Null
    Move-Item -LiteralPath "$ConfigHome\$rel" -Destination "$backup\$rel"
}
$files = Get-ChildItem -LiteralPath $Stage -File -Recurse | Sort-Object { $_.Name -eq 'opencode.jsonc' }
foreach ($file in $files) {
    $rel = [IO.Path]::GetRelativePath($Stage, $file.FullName)
    $target = Join-Path $ConfigHome $rel
    if ((Test-Path -LiteralPath $target) -and (Get-FileHash -LiteralPath $target).Hash -eq (Get-FileHash -LiteralPath $file.FullName).Hash) { continue }
    $pending += $rel
    if ($CheckOnly) { continue }
    $parent = Split-Path $target
    New-Item -ItemType Directory -Force -Path $parent | Out-Null
    $tmp = Join-Path $parent ([IO.Path]::GetRandomFileName())
    try {
        [IO.File]::Copy($file.FullName, $tmp)
        [IO.File]::Move($tmp, $target, $true)
    } finally { [IO.File]::Delete($tmp) }
}
if ($CheckOnly -and $pending.Count) { throw "Out of sync: $($pending -join ', ')" }
if (!$CheckOnly) {
    Write-Host "Managed paths changed: $($pending.Count)"
    if (Test-Path $backup) { Write-Host "Archived: $backup" }
}
