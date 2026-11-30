<#
.SYNOPSIS
  Build ezsh from source and install it for the current user (Windows).

.DESCRIPTION
  Compiles ezsh.exe locally with your own Go toolchain. A binary you build
  yourself never carries the "downloaded from the internet" mark (Mark of the
  Web), so SmartScreen does not block it. Installs to
  %LOCALAPPDATA%\Programs\ezsh and adds that folder to your user PATH
  (no administrator rights needed).

  Run from the repository root:
    powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
  or simply .\scripts\build.ps1 if your execution policy allows local scripts.

.PARAMETER InstallDir
  Where to put ezsh.exe. Default: $env:LOCALAPPDATA\Programs\ezsh

.PARAMETER NoPath
  Do not modify the user PATH.
#>
param(
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\ezsh'),
    [switch]$NoPath
)
$ErrorActionPreference = 'Stop'
Set-Location (Split-Path -Parent $PSScriptRoot)

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    Write-Host 'Go is not installed. Install it with:  winget install GoLang.Go' -ForegroundColor Yellow
    Write-Host 'then open a new terminal and run this script again.'
    exit 1
}

$version = 'dev'
if (Get-Command git -ErrorAction SilentlyContinue) {
    $v = (git describe --tags --always --dirty 2>$null)
    if ($LASTEXITCODE -eq 0 -and $v) { $version = $v.Trim() }
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$out = Join-Path $InstallDir 'ezsh.exe'
Write-Host "Building ezsh $version ..."
go build -trimpath -ldflags "-s -w -X github.com/nware49/ezsh/internal/cli.Version=$version" -o $out ./cmd/ezsh
if ($LASTEXITCODE -ne 0) { throw 'go build failed' }
Write-Host "Installed $out" -ForegroundColor Green

if (-not $NoPath) {
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not (($userPath -split ';') -contains $InstallDir)) {
        $newPath = if ([string]::IsNullOrEmpty($userPath)) { $InstallDir } else { "$userPath;$InstallDir" }
        [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        $env:Path = "$env:Path;$InstallDir"
        Write-Host "Added $InstallDir to your user PATH (open a new terminal to pick it up)."
    }
}

Write-Host ''
Write-Host 'Next steps:'
Write-Host '  1. Enable shell integration (recommended). For PowerShell, add this line to $PROFILE:'
Write-Host '       Invoke-Expression (& ezsh init powershell | Out-String)'
Write-Host '     for example:'
Write-Host '       Add-Content -Path $PROFILE -Value ''Invoke-Expression (& ezsh init powershell | Out-String)'''
Write-Host '     For Command Prompt run:  ezsh init cmd --install'
Write-Host '  2. Open a new terminal and run:  ezsh doctor'
