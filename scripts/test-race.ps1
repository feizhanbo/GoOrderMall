# Run race checks with a portable compiler; restore process-level settings.
$ErrorActionPreference = 'Stop'
$taskRoot = Split-Path $PSScriptRoot -Parent
$compiler = if ($env:CC) { $env:CC } else { Join-Path $taskRoot '.tools\w64devkit\bin\gcc.exe' }
$compiler = (Get-Command $compiler -ErrorAction Stop).Source
$savedPath = $env:PATH
$savedCC = $env:CC
$savedCGO = $env:CGO_ENABLED
try {
    $env:PATH = (Split-Path $compiler -Parent) + ';' + $savedPath
    $env:CC = $compiler
    $env:CGO_ENABLED = '1'
    # Go 1.20 internal linking is incompatible with MinGW-w64 12 __ImageBase.
    & (Join-Path $PSScriptRoot 'go.ps1') test -race -ldflags=-linkmode=external ./...
    $resultCode = $LASTEXITCODE
} finally {
    $env:PATH = $savedPath
    $env:CC = $savedCC
    $env:CGO_ENABLED = $savedCGO
}
exit $resultCode
