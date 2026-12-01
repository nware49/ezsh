<#
.SYNOPSIS
  Build ezsh from source and install it for the current user (Windows).

.DESCRIPTION
  Compiles ezsh.exe locally with your own Go toolchain. A binary you build
  yourself never carries the "downloaded from the internet" mark (Mark of the
  Web), so SmartScreen does not block it. Installs to
  %LOCALAPPDATA%\Programs\ezsh and adds that folder to your user PATH
  (no administrator rights needed).

  It also saves the PowerShell integration script to
  %LOCALAPPDATA%\ezsh\init.ps1 (and refreshes saved Bash, zsh and fish
  scripts), so your profile can load it without starting ezsh.exe.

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

# Save the integration script that $PROFILE loads, so opening a window doesn't
# start ezsh.exe. Saved Bash/zsh/fish scripts (Git Bash, MSYS2) are refreshed
# too: they hold the path to ezsh.exe and should match this build.
$stateDir = Join-Path $env:LOCALAPPDATA 'ezsh'
$saveShells = @('powershell') + @('bash', 'zsh', 'fish' | Where-Object { Test-Path -LiteralPath (Join-Path $stateDir "init.$_") })
foreach ($sh in $saveShells) {
    $saved = $false
    try {
        & $out init $sh --save | Out-Null
        $saved = ($LASTEXITCODE -eq 0)
    } catch { }
    if ($saved) {
        Write-Host "Saved the $sh integration script in $stateDir"
    } else {
        Write-Host "Could not save the $sh integration script. Run this later:  ezsh init $sh --save" -ForegroundColor Yellow
    }
}

Write-Host ''
Write-Host 'Next steps:'
Write-Host '  1. Enable shell integration (recommended). For PowerShell, add this line to $PROFILE:'
Write-Host '       . "$env:LOCALAPPDATA\ezsh\init.ps1"'
Write-Host '     for example:'
Write-Host '       Add-Content -Path $PROFILE -Value ''. "$env:LOCALAPPDATA\ezsh\init.ps1"'''
Write-Host '     For Command Prompt run:  ezsh init cmd --install'
Write-Host '  2. Open a new terminal and run:  ezsh doctor'

# A profile that still runs `ezsh init powershell` starts ezsh.exe in every
# new window, which can take seconds when antivirus scans each launch.
$docs = [Environment]::GetFolderPath('MyDocuments')
$oldProfiles = foreach ($dir in 'PowerShell', 'WindowsPowerShell') {
    foreach ($name in 'Microsoft.PowerShell_profile.ps1', 'profile.ps1') {
        $p = Join-Path (Join-Path $docs $dir) $name
        if ((Test-Path -LiteralPath $p) -and (Select-String -LiteralPath $p -Pattern '^[^#]*\bezsh(\.exe)?\s+init\s+(powershell|pwsh)\b' -Quiet -ErrorAction SilentlyContinue)) { $p }
    }
}
if ($oldProfiles) {
    Write-Host ''
    Write-Host 'Note: these profiles run `ezsh init powershell`, which starts ezsh.exe in every new window:' -ForegroundColor Yellow
    foreach ($p in $oldProfiles) { Write-Host "       $p" }
    Write-Host '     Replace that line with the one in step 1.'
}
