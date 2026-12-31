#Requires -Version 7.0
# Generate only managed files. Resolve live paths independently of the staging directory.
param($Stage, $RepoRoot, $Live, $WorktreeRoot, $NpmRoot)
$ErrorActionPreference = 'Stop'
$source = "$RepoRoot\opencode-config\opencode"
$dest = "$Stage\opencode"
$launch = "$Stage\openchamber\bin\win10"
New-Item -ItemType Directory -Force -Path "$dest\bin","$Stage\cortexkit",$launch | Out-Null
foreach ($name in 'commands','skills','docs','lib','plugins') {
    foreach ($file in Get-ChildItem "$source\$name" -Recurse -File) {
        $rel = [IO.Path]::GetRelativePath($source,$file.FullName)
        if ($rel -match '^plugins\\bitwarden\\|\\__pycache__\\|\\node_modules\\|\.pyc$|^skills\\playwright-cli\\references\\|\\fp\.sh$') { continue }
        $target = Join-Path $dest $rel
        [IO.Directory]::CreateDirectory((Split-Path $target)) | Out-Null
        Copy-Item -LiteralPath $file.FullName -Destination $target
    }
}
Copy-Item "$source\bin\ctx-flush" "$dest\bin"
[IO.File]::WriteAllText("$dest\lib\package.json", '{"type":"module"}')
Copy-Item "$RepoRoot\opencode-config\cortexkit\magic-context.jsonc" "$Stage\cortexkit"
Copy-Item "$RepoRoot\opencode-config\package.json" $Stage
Copy-Item "$PSScriptRoot\AGENTS.win10.md" "$dest\AGENTS.md"
Copy-Item "$PSScriptRoot\start.ps1","$PSScriptRoot\node-path.ps1" $launch
$pwshExe = (Get-Command pwsh.exe -ErrorAction Stop).Source
$launcher = @"
Dim shell, target
Set shell = CreateObject("WScript.Shell")
target = shell.ExpandEnvironmentStrings("%USERPROFILE%") & "\.config\openchamber\bin\win10\start.ps1"
shell.CurrentDirectory = shell.ExpandEnvironmentStrings("%USERPROFILE%")
shell.Run """$pwshExe"" -NoProfile -File """ & target & """ -Foreground -SkipChrome -NoUi", 0, False
"@
[IO.File]::WriteAllText("$launch\OpenChamber.vbs",$launcher,[Text.Encoding]::Unicode)
$cg = "$NpmRoot\@colbymchenry\codegraph\node_modules\@colbymchenry\codegraph-win32-x64"
foreach ($exe in 'node.exe','lib\dist\bin\codegraph.js') {
    if (!(Test-Path "$cg\$exe")) { throw "CodeGraph missing $exe" }
}
[IO.File]::WriteAllText("$dest\plugins\codegraph\windows-root.txt",$cg)

$config = Get-Content "$source\opencode.jsonc" -Raw | ConvertFrom-Json -AsHashtable
if (![IO.Path]::IsPathFullyQualified($WorktreeRoot)) { throw 'Use an absolute Windows worktree path' }
$config.worktree.directory = $WorktreeRoot
$config.instructions = @($config.instructions | Where-Object { $_ -ne '/workspace/.opencode/config/opencode/instructions/personal-knowledge-memory.md' })
$servers = $config.mcp.servers
# Use the local OAuth callback selected by OpenCode.
$servers.posthog.oauth.Remove('redirect_uri')
foreach ($server in $servers.Values) {
    if (!$server.headers) { continue }
    foreach ($key in @($server.headers.Keys)) {
        $server.headers[$key] = $server.headers[$key].Replace('{file:/workspace/.opencode/config/opencode/secrets/',"{file:$Live\opencode\secrets\")
    }
}
$local = [ordered]@{
    argus = @("$env:ProgramFiles\Argus\argus.exe",'--mcp')
    'windows-mcp' = @("$HOME\.local\bin\windows-mcp.exe",'serve')
    misterdownloadmanager = @("$env:ProgramFiles\Mister Download Manager\misterdownloadmanager-mcp.exe")
}
if (!(Test-Path $local.misterdownloadmanager[0])) {
    $local.misterdownloadmanager = @('E:\Program Files\Mister Download Manager\misterdownloadmanager-mcp.exe')
}
foreach ($key in $local.Keys) {
    if (Test-Path -LiteralPath $local[$key][0]) {
        $servers[$key] = [ordered]@{type='local';command=$local[$key]}
    }
}
$current = "$Live\opencode\opencode.jsonc"
if (Test-Path $current) {
    $old = Get-Content $current -Raw | ConvertFrom-Json -AsHashtable
    foreach ($key in $old.mcp.servers.Keys) {
        if (!$servers.Contains($key) -and !$local.Contains($key) -and $key -ne 'codegraph') {
            $servers[$key] = $old.mcp.servers[$key]
        }
    }
}
$json = $config | ConvertTo-Json -Depth 100
if ($json.Contains('/workspace/') -or !$servers.Count -or !$config.model) { throw 'Invalid Windows configuration' }
[IO.File]::WriteAllText("$dest\opencode.jsonc",$json)
python -I "$PSScriptRoot\manuals.py" $dest $RepoRoot
if ($LASTEXITCODE) { throw 'Failed to generate Windows manuals' }
foreach ($required in 'commands\ctx-clean.md','skills\opencode-db\scripts\query.mjs','skills\deep-research\scripts\browse.mjs','lib\sysinfo.ts','plugins\message-search\index.ts') {
    if (!(Test-Path "$dest\$required" -PathType Leaf)) { throw "Missing $required" }
}
