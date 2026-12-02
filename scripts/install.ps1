<#
.SYNOPSIS
  Install ezsh for the current user on Windows:

    irm https://raw.githubusercontent.com/nware49/ezsh/main/scripts/install.ps1 | iex

.DESCRIPTION
  Downloads the latest release of ezsh.exe for this computer, checks it
  against the release's SHA256SUMS, installs it into
  %LOCALAPPDATA%\Programs\ezsh, adds that folder to your user PATH and sets
  up shell integration for PowerShell, and for Git Bash when Git for Windows
  is installed. It needs no administrator rights, and `ezsh` works in the
  window you ran it from straight away.

  PowerShell downloads the file itself, not a browser, so ezsh.exe doesn't
  get the "downloaded from the internet" mark (Mark of the Web) that makes
  SmartScreen ask before running it.

  `irm | iex` can't pass parameters; set these first instead:
    $env:EZSH_VERSION = 'v1.0.0'        install that release instead of the latest
    $env:EZSH_INSTALL_DIR = 'C:\Tools'  install somewhere else
    $env:EZSH_NO_SHELL_SETUP = '1'      don't edit shell profiles
    $env:EZSH_NO_PATH = '1'             don't change the user PATH
  or save the script and run it with -Version, -InstallDir, -NoShellSetup
  and -NoPath.

  To build from source instead, use scripts\build.ps1 in a clone.
#>

# Everything happens inside this function, so `irm | iex` leaves no
# variables or preference changes behind in your session.
function Install-Ezsh {
    [CmdletBinding()]
    param(
        [string]$Version = $env:EZSH_VERSION,
        [string]$InstallDir = $env:EZSH_INSTALL_DIR,
        [switch]$NoPath,
        [switch]$NoShellSetup
    )
    $ErrorActionPreference = 'Stop'
    # Invoke-WebRequest's progress bar slows Windows PowerShell 5.1 downloads a lot.
    $ProgressPreference = 'SilentlyContinue'
    $repo = 'nware49/ezsh'
    if (-not $InstallDir) { $InstallDir = Join-Path $env:LOCALAPPDATA 'Programs\ezsh' }
    if ($env:EZSH_NO_PATH -eq '1') { $NoPath = $true }
    if ($env:EZSH_NO_SHELL_SETUP -eq '1') { $NoShellSetup = $true }

    if ([Environment]::OSVersion.Platform -ne 'Win32NT') {
        throw "ezsh install: this script is for Windows. On Linux, macOS and WSL run:`n  curl -fsSL https://raw.githubusercontent.com/$repo/main/scripts/install.sh | sh"
    }
    # Windows PowerShell 5.1 may not offer TLS 1.2, which GitHub requires.
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    # Which build: x64 or ARM64. An x64 PowerShell on an ARM64 PC still
    # reports the OS architecture here.
    $arch = $null
    try {
        switch ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
            'Arm64' { $arch = 'arm64' }
            'X64' { $arch = 'amd64' }
        }
    } catch { }
    if (-not $arch) {
        $envArch = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
        switch ($envArch) {
            'ARM64' { $arch = 'arm64' }
            'AMD64' { $arch = 'amd64' }
            default { throw "ezsh install: there is no prebuilt ezsh for $envArch Windows. Build it from source: https://github.com/$repo#build-from-source" }
        }
    }

    # Which release: github.com/<repo>/releases/latest redirects to
    # .../releases/tag/<tag>, with no API rate limit; the API is the fallback.
    $tag = $Version
    if (-not $tag) {
        try {
            $r = Invoke-WebRequest -UseBasicParsing -Method Head -Uri "https://github.com/$repo/releases/latest"
            $final = if ($r.BaseResponse.ResponseUri) { $r.BaseResponse.ResponseUri.AbsoluteUri } else { $r.BaseResponse.RequestMessage.RequestUri.AbsoluteUri }
            $tag = ($final -split '/')[-1]
        } catch { }
        if ($tag -notmatch '^v\d') {
            try { $tag = (Invoke-RestMethod -UseBasicParsing -Uri "https://api.github.com/repos/$repo/releases/latest").tag_name } catch { }
        }
        if ($tag -notmatch '^v\d') { throw "ezsh install: could not find the latest release of $repo (is github.com reachable?)" }
    }
    if ($tag -notmatch '^v') { $tag = "v$tag" }
    $asset = "ezsh-$tag-windows-$arch.exe"
    $base = "https://github.com/$repo/releases/download/$tag"

    $tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("ezsh-install-" + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading ezsh $tag for windows/$arch ..."
        $file = Join-Path $tmp $asset
        $sums = Join-Path $tmp 'SHA256SUMS'
        try {
            Invoke-WebRequest -UseBasicParsing -Uri "$base/$asset" -OutFile $file
            Invoke-WebRequest -UseBasicParsing -Uri "$base/SHA256SUMS" -OutFile $sums
        } catch {
            throw "ezsh install: could not download $base/$asset ($($_.Exception.Message))"
        }
        $want = $null
        foreach ($line in Get-Content -LiteralPath $sums) {
            $parts = $line.Trim() -split '\s+'
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $asset) { $want = $parts[0].ToLowerInvariant() }
        }
        if (-not $want) { throw "ezsh install: $asset is not listed in the release's SHA256SUMS" }
        $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $file).Hash.ToLowerInvariant()
        if ($got -ne $want) { throw "ezsh install: checksum mismatch for $asset (expected $want, got $got); nothing was installed" }
        Write-Host 'Checksum OK'

        # Move into place. A running ezsh.exe can't be overwritten, but it can
        # be renamed out of the way.
        New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
        $exe = Join-Path $InstallDir 'ezsh.exe'
        $old = "$exe.old"
        Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue
        if (Test-Path -LiteralPath $exe) { Move-Item -LiteralPath $exe -Destination $old -Force }
        Move-Item -LiteralPath $file -Destination $exe -Force
        Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue
    } finally {
        Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
    & $exe --version | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "ezsh install: the downloaded ezsh.exe does not run on this computer" }
    Write-Host "Installed $exe ($tag)" -ForegroundColor Green

    if (-not $NoPath) {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        if (-not (($userPath -split ';') -contains $InstallDir)) {
            $newPath = if ([string]::IsNullOrEmpty($userPath)) { $InstallDir } else { "$userPath;$InstallDir" }
            [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
            Write-Host "Added $InstallDir to your user PATH."
        }
        if (-not (($env:Path -split ';') -contains $InstallDir)) { $env:Path = "$env:Path;$InstallDir" }
    }

    # Shell integration: PowerShell always; Git Bash if Git for Windows is
    # installed or ~/.bashrc already loads ezsh. Saved scripts for other
    # shells are kept up to date by ezsh itself.
    $setUp = @()
    if (-not $NoShellSetup) {
        $setUp += 'powershell'
        # git.exe can be in Git\cmd, Git\bin or Git\<mingw64|ucrt64>\bin, so
        # look upwards from it for the folder that holds git-bash.exe.
        $gitRoots = @()
        $gitCmd = Get-Command git -ErrorAction SilentlyContinue
        if ($gitCmd) {
            $dir = Split-Path -Parent $gitCmd.Source
            for ($i = 0; $i -lt 3 -and $dir; $i++) { $gitRoots += $dir; $dir = Split-Path -Parent $dir }
        }
        $gitRoots += @((Join-Path $env:ProgramFiles 'Git'), (Join-Path $env:LOCALAPPDATA 'Programs\Git'))
        $gitBash = $gitRoots | Where-Object { Test-Path -LiteralPath (Join-Path $_ 'git-bash.exe') } | Select-Object -First 1
        $homeDir = if ($env:HOME) { $env:HOME } else { $env:USERPROFILE }
        $bashrc = Join-Path $homeDir '.bashrc'
        $bashrcHasEzsh = (Test-Path -LiteralPath $bashrc) -and (Select-String -LiteralPath $bashrc -SimpleMatch 'ezsh' -Quiet)
        if ($gitBash -or $bashrcHasEzsh) { $setUp += 'bash' }
    }
    Write-Host ''
    foreach ($sh in $setUp) {
        Write-Host "Setting up $sh integration ..."
        & $exe init $sh --install | ForEach-Object { Write-Host "  $_" }
        if ($LASTEXITCODE -ne 0) {
            Write-Host "  Could not set up $sh. Run this later:  ezsh init $sh --install" -ForegroundColor Yellow
        }
    }

    # Profiles (and the saved init.ps1) are scripts, which the Restricted
    # and AllSigned policies don't load. Say so instead of changing it.
    $policy = Get-ExecutionPolicy
    $canLoad = @('Restricted', 'AllSigned') -notcontains $policy
    if ($setUp -contains 'powershell') {
        if ($canLoad) {
            # Load the integration into this window too, so `ezsh` works now.
            $init = Join-Path $env:LOCALAPPDATA 'ezsh\init.ps1'
            if (Test-Path -LiteralPath $init) {
                try { . $init } catch { }
            }
        } else {
            Write-Host ''
            Write-Host "Note: PowerShell's execution policy is $policy, so it won't load your profile or the ezsh integration." -ForegroundColor Yellow
            Write-Host '     To allow scripts you write or install yourself, run:'
            Write-Host '       Set-ExecutionPolicy -Scope CurrentUser RemoteSigned'
        }
    }

    Write-Host ''
    Write-Host 'Next steps:'
    Write-Host '  1. Run:  ezsh doctor'
    Write-Host '  2. Type a request at your prompt and press Ctrl+G, or run:  ezsh <request>'
    Write-Host '  For Command Prompt, run once:  ezsh init cmd --install'
    if (-not (Get-Command ollama -ErrorAction SilentlyContinue)) {
        Write-Host '  For local models, install Ollama (https://ollama.com/download); ezsh offers to'
        Write-Host '  download the recommended model the first time. Or use your Codex or Claude'
        Write-Host '  sign-in:  ezsh config set provider codex   (or claude)'
    }
    if ($NoShellSetup) {
        Write-Host '  Shell integration was not set up. To add it:  ezsh init powershell --install'
    }
}

try {
    Install-Ezsh @args
} finally {
    Remove-Item Function:\Install-Ezsh -ErrorAction SilentlyContinue
}
