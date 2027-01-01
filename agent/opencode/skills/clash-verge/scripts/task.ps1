#Requires -Version 7.0
param([ValidateSet('Plan','Install','Remove')] [string]$Action = 'Plan', [switch]$WithMemory)
$ErrorActionPreference = 'Stop'
$user = [Security.Principal.WindowsIdentity]::GetCurrent()
$name = "ClashSelector-$($user.User.Value)"
$legacy = Join-Path $env:LOCALAPPDATA 'ClashSelector\clash-selector.exe'
$launcher = Join-Path $env:LOCALAPPDATA 'GoCat\gocat.exe'
$arguments = if ($WithMemory) { 'serve memory clash' } else { 'serve clash' }
$task = Get-ScheduledTask -TaskPath '\' | Where-Object TaskName -eq $name
if ($Action -eq 'Plan') {
    return [pscustomobject]@{ Task=$name; State=$task.State; Current=$task.Actions.Execute; CurrentArguments=$task.Actions.Arguments; Command=$launcher; Arguments=$arguments }
}
if ($Action -eq 'Remove') {
    if (!$task) { return }
    $old = $task.Actions.Execute -eq $legacy -and !$task.Actions.Arguments
    $current = $task.Actions.Execute -eq $launcher -and $task.Actions.Arguments -eq $arguments
    if ($task.Actions.Count -ne 1 -or !($old -or $current)) {
        throw 'Task command differs; check it manually.'
    }
    Stop-ScheduledTask -InputObject $task
    Unregister-ScheduledTask -InputObject $task -Confirm:$false
    return
}
if ($task) { throw 'Task already exists.' }
if ($WithMemory -and [Environment]::GetEnvironmentVariable('MEMORY_MODE','User') -ne 'client') {
    throw 'Configure persistent user MEMORY_MODE=client and client settings before installing the combined task.'
}
$settings = New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero) `
    -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user.Name
$principal = New-ScheduledTaskPrincipal -UserId $user.Name -LogonType Interactive -RunLevel Limited
$previous = $env:GOARCH
$config = if ($env:XDG_CONFIG_HOME) { $env:XDG_CONFIG_HOME } else { Join-Path $HOME '.config' }
$checkout = (Get-Content -Raw (Join-Path $config 'agent-environment.json') | ConvertFrom-Json).source.checkout
if (!$checkout) { throw 'Missing environment checkout. Apply the Windows profile first.' }
Push-Location (Join-Path $checkout 'gocat')
try {
    $env:GOARCH = 'amd64'
    New-Item -ItemType Directory -Force (Split-Path $launcher) | Out-Null
    go build -trimpath -ldflags '-H=windowsgui -s -w' -o $launcher ./cmd/gocat
    if ($LASTEXITCODE -ne 0) { throw 'Go build failed.' }
} finally {
    $env:GOARCH = $previous
    Pop-Location
}
$command = New-ScheduledTaskAction -Execute $launcher -Argument $arguments -WorkingDirectory (Split-Path $launcher)
Register-ScheduledTask -TaskName $name -Action $command -Trigger $trigger -Principal $principal -Settings $settings
Start-ScheduledTask -TaskName $name
Get-ScheduledTask -TaskName $name
