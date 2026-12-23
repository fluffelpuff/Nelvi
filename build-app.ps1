# Windows native wrapper for the canonical Nelvi Docker desktop builders.
$ErrorActionPreference = 'Stop'
& (Join-Path $PSScriptRoot 'nelvi.ps1') build-app @args
exit $LASTEXITCODE
