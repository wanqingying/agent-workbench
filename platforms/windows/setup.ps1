param([ValidateSet('plan','install','apply','check')][string]$Action = 'plan', [switch]$Replace)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\node-path.ps1"
$options = @()
if ($Replace) { $options += '--replace' }
& python -X utf8 (Join-Path $PSScriptRoot '..\..\agent\runtime\environment.py') $Action windows @options
exit $LASTEXITCODE
