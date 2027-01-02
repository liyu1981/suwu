# suwu installer for Windows — PowerShell (runs on 5.1 and pwsh 7).
#
#   irm https://raw.githubusercontent.com/liyu1981/suwu/refs/heads/master/install.ps1 | iex
#
# Mirrors install.sh: fetch the latest GitHub release, install suwu.exe to
# %USERPROFILE%\.local\bin (override with $env:SUWU_INSTALL_DIR), add it to
# the user PATH, then run the interactive onboarding wizard.
#
# suwu itself requires PowerShell 7 (pwsh) for every terminal session; the
# prerequisite check below runs before anything is installed. When pwsh is
# missing the installer offers winget (prompt only, never silent) and stops.
#
# suwu is unsigned: SmartScreen may warn on first run — "More info" ->
# "Run anyway", or right-click -> Properties -> Unblock.

$ErrorActionPreference = 'Stop'

$Repo = 'liyu1981/suwu'
if ($env:SUWU_INSTALL_DIR) {
    $InstallDir = $env:SUWU_INSTALL_DIR
} else {
    $InstallDir = Join-Path $env:USERPROFILE '.local\bin'
}

function Info($msg) { Write-Host "-> $msg" -ForegroundColor Blue }
function Warn($msg) { Write-Host "-> $msg" -ForegroundColor Yellow }
function Die($msg)  { Write-Host "! $msg" -ForegroundColor Red; exit 1 }

# ── pwsh 7 prerequisite ──
if (-not (Get-Command pwsh -ErrorAction SilentlyContinue)) {
    Warn 'PowerShell 7 (pwsh) is required by suwu but was not found on PATH.'
    if (Get-Command winget -ErrorAction SilentlyContinue) {
        $answer = Read-Host 'Install PowerShell 7 now with winget? [y/N]'
        if ($answer -match '^[yY]') {
            winget install --id Microsoft.PowerShell --source winget
            Die 'PowerShell 7 installed — open a new terminal (PATH refresh), then re-run this installer.'
        }
    }
    Die 'Install PowerShell 7 from https://aka.ms/powershell (or: winget install Microsoft.PowerShell), then re-run this installer.'
}

# ── detect arch ──
switch ($env:PROCESSOR_ARCHITECTURE) {
    'AMD64' { $Arch = 'amd64' }
    'ARM64' { $Arch = 'arm64' }
    default { Die "unsupported architecture: $($env:PROCESSOR_ARCHITECTURE)" }
}

# ── fetch latest release ──
Info 'fetching latest release from GitHub...'
$apiUrl = "https://api.github.com/repos/$Repo/releases/latest"
$headers = @{ 'User-Agent' = 'suwu-installer'; 'Accept' = 'application/vnd.github+json' }
if ($env:GITHUB_TOKEN) { $headers['Authorization'] = "Bearer $($env:GITHUB_TOKEN)" }
try {
    $release = Invoke-RestMethod -Uri $apiUrl -Headers $headers -UseBasicParsing
} catch {
    Die "failed to fetch release info (are you offline or rate-limited?): $_"
}
$version = $release.tag_name
if (-not $version) { Die 'could not parse version from GitHub response' }
$assetVersion = $version.TrimStart('v')
$assetName = "suwu-$assetVersion-windows-$Arch.zip"
$downloadUrl = "https://github.com/$Repo/releases/download/$version/$assetName"
Info "version: $version"
Info "asset:   $assetName"

# ── download, extract, install ──
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ('suwu-' + [System.IO.Path]::GetRandomFileName())
New-Item -ItemType Directory -Path $tmp | Out-Null
try {
    $zip = Join-Path $tmp $assetName
    Info "downloading $downloadUrl..."
    try {
        Invoke-WebRequest -Uri $downloadUrl -OutFile $zip -UseBasicParsing
    } catch {
        Die "download failed — check that release $version exists with asset $assetName"
    }

    Info 'extracting...'
    $extract = Join-Path $tmp 'extract'
    Expand-Archive -Path $zip -DestinationPath $extract -Force
    $bin = Get-ChildItem -Path $extract -Filter 'suwu.exe' -Recurse -File | Select-Object -First 1
    if (-not $bin) { Die 'suwu.exe not found in archive' }

    New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    $dest = Join-Path $InstallDir 'suwu.exe'
    Copy-Item $bin.FullName $dest -Force

    # ── user PATH ──
    $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $userPath) { $userPath = '' }
    $onPath = (($userPath -split ';') -contains $InstallDir)
    if (-not $onPath) {
        [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ';' + $InstallDir), 'User')
        $env:Path = $env:Path.TrimEnd(';') + ';' + $InstallDir
        Info "added $InstallDir to your user PATH (new shells pick it up automatically)"
    }

    Info "installed $dest $version"
    Warn 'suwu is unsigned: if SmartScreen blocks it, choose "More info" -> "Run anyway" (or right-click -> Properties -> Unblock).'

    # ── onboard ──
    if ([Environment]::UserInteractive -and $Host.Name -notmatch 'NonInteractive') {
        Info 'running interactive suwu onboard wizard...'
        & $dest onboard
    } else {
        Info "non-interactive shell — run '$dest onboard' from a terminal to finish setup."
    }
} finally {
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}