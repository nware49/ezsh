<#
.SYNOPSIS
  Build ezsh from source and install it for the current user (Windows).

.DESCRIPTION
  Compiles ezsh.exe locally with your own Go toolchain. A binary you build
  yourself never carries the "downloaded from the internet" mark (Mark of the
  Web), so SmartScreen does not block it. Installs to
  %LOCALAPPDATA%\Programs\ezsh and adds that folder to your user PATH
  (no administrator rights needed).

  It also sets up shell integration: it saves the integration script to
  %LOCALAPPDATA%\ezsh and adds a marked block that loads it to your
  PowerShell profile(s), and to ~/.bashrc when Git for Windows is installed.
  Running it again updates the block instead of adding another. Remove it
  with `ezsh init <shell> --uninstall`.

  Run from the repository root:
    powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
  or simply .\scripts\build.ps1 if your execution policy allows local scripts.

.PARAMETER InstallDir
  Where to put ezsh.exe. Default: $env:LOCALAPPDATA\Programs\ezsh

.PARAMETER NoPath
  Do not modify the user PATH.

.PARAMETER NoShellSetup
  Do not edit shell profiles (already saved integration scripts are still
  refreshed).
#>
param(
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\ezsh'),
    [switch]$NoPath,
    [switch]$NoShellSetup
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

# Shell integration. Each shell's profile loads a saved script, so opening a
# window doesn't start ezsh.exe; the saved scripts hold the path to ezsh.exe,
# so they are rewritten on every build.
#   - PowerShell: always (Windows PowerShell, and PowerShell 7 if installed).
#   - Git Bash: if Git for Windows is installed, or ~/.bashrc already has it.
#   - zsh / fish (MSYS2, Cygwin): refreshed if you set them up before.
# -NoShellSetup only refreshes scripts that are already saved.
$stateDir = Join-Path $env:LOCALAPPDATA 'ezsh'
function Test-Saved($sh) { Test-Path -LiteralPath (Join-Path $stateDir "init.$sh") }

$install = @()
if (-not $NoShellSetup) {
    $install += 'powershell'
    # Git for Windows: git.exe can be in Git\cmd, Git\bin or Git\<mingw64|ucrt64>\bin,
    # so look upwards from it for the folder that holds git-bash.exe.
    $gitRoots = @()
    $gitCmd = Get-Command git -ErrorAction SilentlyContinue
    if ($gitCmd) {
        $dir = Split-Path -Parent $gitCmd.Source
        for ($i = 0; $i -lt 3 -and $dir; $i++) { $gitRoots += $dir; $dir = Split-Path -Parent $dir }
    }
    $gitRoots += @((Join-Path $env:ProgramFiles 'Git'), (Join-Path $env:LOCALAPPDATA 'Programs\Git'))
    $gitBash = $gitRoots | Where-Object { Test-Path -LiteralPath (Join-Path $_ 'git-bash.exe') } |
        ForEach-Object { Join-Path $_ 'bin\bash.exe' } | Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
    $home_ = if ($env:HOME) { $env:HOME } else { $env:USERPROFILE }
    $bashrc = Join-Path $home_ '.bashrc'
    $bashrcHasEzsh = (Test-Path -LiteralPath $bashrc) -and (Select-String -LiteralPath $bashrc -SimpleMatch 'ezsh' -Quiet)
    if ($gitBash -or $bashrcHasEzsh -or (Test-Saved 'bash')) { $install += 'bash' }
}
$refresh = @('powershell', 'bash', 'zsh', 'fish') | Where-Object { ($install -notcontains $_) -and ((Test-Saved $_) -or $_ -eq 'powershell') }

Write-Host ''
foreach ($sh in $install) {
    Write-Host "Setting up $sh integration ..."
    & $out init $sh --install | ForEach-Object { Write-Host "  $_" }
    if ($LASTEXITCODE -ne 0) {
        Write-Host "  Could not set up $sh. Run this later:  ezsh init $sh --install" -ForegroundColor Yellow
    }
}
foreach ($sh in $refresh) {
    & $out init $sh --save | Out-Null
    if ($LASTEXITCODE -eq 0) {
        Write-Host "Refreshed the saved $sh integration script in $stateDir"
    } else {
        Write-Host "Could not save the $sh integration script. Run this later:  ezsh init $sh --save" -ForegroundColor Yellow
    }
}

Write-Host ''
Write-Host 'Next steps:'
Write-Host '  1. Open a new terminal and run:  ezsh doctor'
Write-Host '  2. Type a request at your prompt and press Ctrl+G, or run:  ezsh <request>'
Write-Host '  For Command Prompt, run once:  ezsh init cmd --install'
if ($NoShellSetup) {
    Write-Host '  Shell integration was not set up (-NoShellSetup). To add it:  ezsh init powershell --install'
}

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
