#Requires -Version 7.0
param([ValidateSet('Plan','Install','Remove')] [string]$Action = 'Plan')
$ErrorActionPreference = 'Stop'
$user = [Security.Principal.WindowsIdentity]::GetCurrent()
$name = "ClashSelector-$($user.User.Value)"
$launcher = Join-Path $env:LOCALAPPDATA 'ClashSelector\clash-selector.exe'
$task = Get-ScheduledTask -TaskPath '\' | Where-Object TaskName -eq $name
if ($Action -eq 'Plan') {
    return [pscustomobject]@{ Task=$name; State=$task.State; Command=$launcher }
}
if ($Action -eq 'Remove') {
    if (!$task) { return }
    if ($task.Actions.Count -ne 1 -or $task.Actions.Execute -ne $launcher -or $task.Actions.Arguments) {
        throw 'Task command differs; check it manually.'
    }
    Stop-ScheduledTask -InputObject $task
    Unregister-ScheduledTask -InputObject $task -Confirm:$false
    return
}
if ($task) { throw 'Task already exists.' }
$settings = New-ScheduledTaskSettingsSet -MultipleInstances IgnoreNew -ExecutionTimeLimit ([TimeSpan]::Zero) `
    -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1)
$trigger = New-ScheduledTaskTrigger -AtLogOn -User $user.Name
$principal = New-ScheduledTaskPrincipal -UserId $user.Name -LogonType Interactive -RunLevel Limited
$previous = $env:GOARCH
Push-Location (Join-Path $PSScriptRoot '../selector')
try {
    $env:GOARCH = 'amd64'
    New-Item -ItemType Directory -Force (Split-Path $launcher) | Out-Null
    go build -trimpath -ldflags '-H=windowsgui -s -w' -o $launcher .
    if ($LASTEXITCODE -ne 0) { throw 'Go build failed.' }
} finally {
    $env:GOARCH = $previous
    Pop-Location
}
$command = New-ScheduledTaskAction -Execute $launcher
Register-ScheduledTask -TaskName $name -Action $command -Trigger $trigger -Principal $principal -Settings $settings
Start-ScheduledTask -TaskName $name
Get-ScheduledTask -TaskName $name
