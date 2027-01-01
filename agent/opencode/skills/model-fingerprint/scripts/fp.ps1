#Requires -Version 7.0
$ErrorActionPreference = 'Stop'
$data = $env:XDG_DATA_HOME ? $env:XDG_DATA_HOME : "$HOME\.local\share"
$venv = Join-Path $data 'model-fingerprint\venv'
$python = Join-Path $venv 'Scripts\python.exe'
if ($args[0] -eq 'setup') {
    python -m venv $venv
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    & $python -m pip install --only-binary=:all: lmfpd==0.4.0 'zstandard; python_version < "3.14"'
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
}
if (!(Test-Path $python)) { throw 'Run pwsh -NoProfile -File scripts\fp.ps1 setup first' }
if ($args[0] -in 'auto','session' -and !$env:OPENCODE_BINARY) {
    $env:OPENCODE_BINARY = Join-Path (npm.cmd root -g) '@opencode\cli\bin\opencode.exe'
}
$env:OPENBLAS_NUM_THREADS = '1'
& $python -I "$PSScriptRoot\fp.py" @args
exit $LASTEXITCODE
