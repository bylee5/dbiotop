# Build the Linux x86_64 binary from Windows: .\build.ps1   (add -Test to run tests first)
param([switch]$Test)
$ErrorActionPreference = 'Stop'
if (-not (Get-Command go -ErrorAction SilentlyContinue)) { $env:PATH = "C:\Program Files\Go\bin;$env:PATH" }
Set-Location $PSScriptRoot
if ($Test) { go test ./... }
$version = (git describe --tags --always --dirty 2>$null)
if (-not $version) { $version = '0.1.0-dev' }
$env:CGO_ENABLED = '0'; $env:GOOS = 'linux'; $env:GOARCH = 'amd64'
try {
    go vet ./...
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o bin/dbiotop ./cmd/dbiotop
} finally {
    Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED
}
Write-Host "built bin/dbiotop ($version)"
