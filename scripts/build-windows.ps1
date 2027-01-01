#requires -Version 5.1
<#
  Build the Windows single-file executable (Go + embedded WebView2 UI).
  Usage:
    powershell -ExecutionPolicy Bypass -File scripts\build-windows.ps1
    powershell -ExecutionPolicy Bypass -File scripts\build-windows.ps1 -Out dist\custom.exe
#>
param(
  [string]$Out = ""
)

$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $PSScriptRoot
$desktop = Join-Path $root "desktop"
if (-not $Out) { $Out = Join-Path $root "dist\catTV-1.0.1-windows-x64.exe" }
elseif (-not [System.IO.Path]::IsPathRooted($Out)) { $Out = Join-Path $root $Out }

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
  throw "Go 1.23+ is required (https://go.dev/dl/). Install it or add it to PATH."
}

$distDir = Split-Path -Parent $Out
if ($distDir -and -not (Test-Path $distDir)) { New-Item -ItemType Directory -Force -Path $distDir | Out-Null }

Push-Location (Join-Path $desktop "webui")
try { go run pack_embed.go } finally { Pop-Location }

Push-Location $desktop
try {
  $env:CGO_ENABLED = "0"
  # -trimpath keeps local paths out of the binary; -s -w strips symbols; -H=windowsgui hides the console.
  go build -trimpath -ldflags "-s -w -H=windowsgui -buildid=" -o $Out .
  if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
  Pop-Location
}

$size = [math]::Round((Get-Item $Out).Length / 1MB, 2)
Write-Host "Built $Out ($size MB)"
