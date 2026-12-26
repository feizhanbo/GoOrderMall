# Forward arguments to the pinned Go toolchain without changing system settings.
$ErrorActionPreference = 'Stop'
$taskRoot = Split-Path $PSScriptRoot -Parent
$goExe = if ($env:ORDERSYS_GO) { $env:ORDERSYS_GO } else { 'D:\Go\bin\go.exe' }
if (-not (Test-Path -LiteralPath $goExe -PathType Leaf)) { throw "Go executable not found: $goExe" }
$savedEnv = @{}
foreach ($name in @('GOROOT', 'GOCACHE', 'GOMODCACHE', 'GOPROXY')) {
    $savedEnv[$name] = [Environment]::GetEnvironmentVariable($name, 'Process')
}
Push-Location $taskRoot
try {
    $env:GOROOT = Split-Path (Split-Path $goExe -Parent) -Parent
    $env:GOCACHE = Join-Path $taskRoot '.cache\go-build'
    $env:GOMODCACHE = Join-Path $taskRoot '.cache\gomod'
    if (-not $env:GOPROXY) { $env:GOPROXY = 'https://proxy.golang.org,direct' }
    $version = & $goExe version
    if ($LASTEXITCODE -ne 0 -or $version -notmatch '^go version go1\.20\.4 ') {
        throw "Expected Go 1.20.4; got: $version"
    }
    & $goExe @args
    $resultCode = $LASTEXITCODE
} finally {
    Pop-Location
    foreach ($name in $savedEnv.Keys) { [Environment]::SetEnvironmentVariable($name, $savedEnv[$name], 'Process') }
}
exit $resultCode
