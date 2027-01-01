param([ValidateSet('plan','install','apply','check')][string]$Action = 'plan', [switch]$Replace)
$ErrorActionPreference = 'Stop'
$options = @()
if ($Replace) { $options += '--replace' }
& python (Join-Path $PSScriptRoot '..\..\agent\runtime\environment.py') $Action windows @options
exit $LASTEXITCODE
