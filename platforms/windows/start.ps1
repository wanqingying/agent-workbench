#Requires -Version 5.1
[CmdletBinding(DefaultParameterSetName='Web')]
param(
    [Parameter(ParameterSetName='Web')][ValidateRange(1,65535)][int]$Port = 3000,
    [Parameter(ParameterSetName='Web')][switch]$NoUi,
    [Parameter(ParameterSetName='Cli', Mandatory=$true)][switch]$Cli,
    [switch]$SkipChrome
)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\node-path.ps1"
$configRoot = if ($env:XDG_CONFIG_HOME) { $env:XDG_CONFIG_HOME } else { Join-Path $HOME '.config' }
$envFile = Join-Path $configRoot 'opencode\.env'
if (!$SkipChrome) {
    try { & "$PSScriptRoot\browser.ps1" }
    catch { Write-Warning "Optional browser: $_" }
}
$loaded = @()
try {
    if (Test-Path -LiteralPath $envFile -PathType Leaf) {
        foreach ($line in [IO.File]::ReadAllLines($envFile)) {
            if ($line -notmatch '^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(.*?)\s*$') { continue }
            $name = $Matches[1]
            $value = $Matches[2] -replace '^([''"])(.*)\1$', '$2'
            if (!$value -or (Test-Path -LiteralPath "Env:$name")) { continue }
            Set-Item -LiteralPath "Env:$name" -Value $value
            $loaded += $name
        }
    }
    $stored = Test-Path -LiteralPath (Join-Path $configRoot 'secrets\agent-env.json') -PathType Leaf
    $loader = Join-Path $configRoot 'opencode\bin\agent-env.py'
    if (!$stored -and !$env:EMBEDDING_API_KEY) { Write-Warning 'EMBEDDING_API_KEY missing; check opencode\.env.' }
    if ($Cli) {
        if ($stored) { & python -I $loader run -- (Get-Command opencode.cmd -CommandType Application).Source }
        else { & opencode.cmd }
        if ($LASTEXITCODE -ne 0) { throw "OpenCode exited with code $LASTEXITCODE." }
        return
    }

    $url = "http://127.0.0.1:$Port"
    $tcp = New-Object Net.Sockets.TcpClient
    try { $tcp.Connect('127.0.0.1', $Port) }
    catch [Net.Sockets.SocketException] {
        if ($_.Exception.SocketErrorCode -ne 'ConnectionRefused') { throw }
    }
    finally { $listening = $tcp.Connected; $tcp.Dispose() }
    if ($listening) {
        Write-Host 'Reusing listener; existing processes keep their original environment.'
    } else {
        if ($stored) { & python -I $loader run -- (Get-Command openchamber.cmd -CommandType Application).Source serve --host 127.0.0.1 --port $Port }
        else { & openchamber.cmd serve --host 127.0.0.1 --port $Port }
        if ($LASTEXITCODE -ne 0) { throw "OpenChamber exited with code $LASTEXITCODE." }
    }
    $expected = (Get-Content -Raw -LiteralPath "$PSScriptRoot\..\..\agent\runtime\versions.json" | ConvertFrom-Json).openchamber
    $deadline = [DateTime]::UtcNow.AddSeconds(90)
    do {
        try { $health = Invoke-RestMethod "$url/health" -TimeoutSec 3 -MaximumRedirection 0 }
        catch { $health = $null }
        if ($health) {
            if ($health.openchamberVersion -ne $expected) {
                throw "Expected OpenChamber $expected on port $Port. Check the running service."
            }
            if ($health.isOpenCodeReady -eq $true -and $health.openCodeRunning -eq $true) {
                Write-Host "OpenChamber $expected and OpenCode ready: $url/"
                if (!$NoUi) { Start-Process "$url/" }
                return
            }
        }
        Start-Sleep -Seconds 1
    } while ([DateTime]::UtcNow -lt $deadline)
    throw "Service not ready: $url/health. Check openchamber.cmd logs -p $Port."
} finally {
    foreach ($key in $loaded) { Remove-Item -LiteralPath "Env:$key" -ErrorAction SilentlyContinue }
}
