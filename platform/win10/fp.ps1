#Requires -Version 7.0
$ErrorActionPreference = 'Stop'
$python = "$HOME\.local\share\model-fingerprint\venv\Scripts\python.exe"
if ($args[0] -eq 'setup') {
    python -m venv (Split-Path (Split-Path $python))
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    & $python -m pip install --only-binary=:all: lmfpd==0.4.0 'zstandard; python_version < "3.14"'
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
}
if (!(Test-Path $python)) { throw 'Run pwsh -NoProfile -File scripts\fp.ps1 setup first' }
if (!$env:OPENCODE_BINARY) {
    $env:OPENCODE_BINARY = Join-Path (npm.cmd root -g) '@opencode\cli\bin\opencode.exe'
}
$env:OPENBLAS_NUM_THREADS = '1'
& $python -I "$PSScriptRoot\fp.py" @args
exit $LASTEXITCODE
