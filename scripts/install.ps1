# install.ps1 — Install or update the Roboticus autonomous agent runtime on Windows.
#
# Usage:
#   irm https://roboticus.ai/install.ps1 | iex
#   .\install.ps1 -Version v2026.04.10
#
# Installs to %LOCALAPPDATA%\roboticus\ and adds to user PATH.

[CmdletBinding()]
param(
    [string]$Version = "",
    [string]$InstallDir = ""
)

$ErrorActionPreference = "Stop"

$Repo = "robot-accomplice/roboticus"
$BinaryName = "roboticus.exe"

if (-not $InstallDir) {
    $InstallDir = Join-Path $env:LOCALAPPDATA "roboticus"
}

# ── CLI design language ──────────────────────────────────────────────────────
# Mirrors the Roboticus theme: ▌ section rule, ✓/⚠/→ status glyphs, cyan accent /
# green ok / yellow warn. Honors NO_COLOR.
$UseColor = -not $env:NO_COLOR
function Write-Section($t) { Write-Host ""; if ($UseColor) { Write-Host "  ▌ $t" -ForegroundColor Cyan } else { Write-Host "  ▌ $t" }; Write-Host "" }
function Write-Step($t)    { if ($UseColor) { Write-Host "  → " -ForegroundColor Cyan -NoNewline; Write-Host $t } else { Write-Host "  → $t" } }
function Write-Ok($t)      { if ($UseColor) { Write-Host "  ✓ $t" -ForegroundColor Green } else { Write-Host "  ✓ $t" } }
function Write-WarnLine($t){ if ($UseColor) { Write-Host "  ⚠ $t" -ForegroundColor Yellow } else { Write-Host "  ⚠ $t" } }

function Get-Platform {
    $arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture
    switch ($arch) {
        "X64"   { return "amd64" }
        "Arm64" { return "arm64" }
        default {
            Write-Error "Unsupported architecture: $arch"
            exit 1
        }
    }
}

function Get-LatestVersion {
    $url = "https://api.github.com/repos/$Repo/releases/latest"
    $response = Invoke-RestMethod -Uri $url -Headers @{ "Accept" = "application/vnd.github+json" }
    return $response.tag_name
}

function Get-ExpectedChecksum {
    param([string]$ChecksumFile, [string]$ArtifactName)
    $lines = Get-Content $ChecksumFile
    foreach ($line in $lines) {
        $parts = $line -split '\s+'
        if ($parts.Count -ge 2 -and $parts[1] -eq $ArtifactName) {
            return $parts[0]
        }
    }
    Write-Error "No checksum found for $ArtifactName in SHA256SUMS.txt"
    exit 1
}

function Test-Checksum {
    param([string]$FilePath, [string]$ExpectedHash)
    $actual = (Get-FileHash -Path $FilePath -Algorithm SHA256).Hash.ToLower()
    if ($actual -ne $ExpectedHash.ToLower()) {
        Write-Error "Checksum verification failed!`n  expected: $ExpectedHash`n  got:      $actual"
        exit 1
    }
}

function Invoke-RoboticusDownload {
    param(
        [string]$Uri,
        [string]$OutFile
    )

    $delay = 2
    for ($attempt = 1; $attempt -le 4; $attempt++) {
        try {
            Invoke-WebRequest -Uri $Uri -OutFile $OutFile -UseBasicParsing
            return
        }
        catch {
            if ($attempt -ge 4) {
                throw
            }
            Write-Warning "Download failed for $Uri; retrying in ${delay}s..."
            Start-Sleep -Seconds $delay
            $delay *= 2
        }
    }
}

function Add-ToPath {
    param([string]$Dir)

    # Pre-v1.0.6 this function used substring matching
    # (`$userPath -notlike "*$Dir*"`) which is both false-positive and
    # false-negative prone. For example:
    #   Dir = "C:\roboticus"
    #   existing PATH contains "C:\roboticus-old"
    #   substring match says "already present" — we skip the add, so
    #   the install dir silently never gets on PATH.
    # Or:
    #   Dir = "C:\Tools"
    #   existing PATH contains "C:\ToolsPrev"
    #   again: false positive.
    #
    # v1.0.6: split PATH on `;` and compare entries exactly (case-
    # insensitive on Windows). Trailing backslashes are normalized so
    # "C:\roboticus" and "C:\roboticus\" are treated as the same entry.
    $userPath = [Environment]::GetEnvironmentVariable("Path", "User")
    if (-not $userPath) { $userPath = "" }

    $normalizedTarget = $Dir.TrimEnd("\").ToLower()
    $entries = @()
    foreach ($raw in $userPath.Split(";")) {
        $trimmed = $raw.Trim()
        if ($trimmed) { $entries += $trimmed }
    }

    $alreadyPresent = $false
    foreach ($e in $entries) {
        if ($e.TrimEnd("\").ToLower() -eq $normalizedTarget) {
            $alreadyPresent = $true
            break
        }
    }

    if ($alreadyPresent) {
        Write-Host "$Dir already on user PATH; leaving PATH unchanged."
        return
    }

    # Rebuild PATH by appending the new entry, preserving existing
    # entries verbatim (we don't mutate casing or trailing-slash shape
    # of entries the operator may have added intentionally).
    $newUserPath = ($entries + $Dir) -join ";"
    [Environment]::SetEnvironmentVariable("Path", $newUserPath, "User")
    $env:Path = "$env:Path;$Dir"
    Write-Host "Added $Dir to user PATH."
}

function Install-VoiceRuntime {
    param(
        [string]$Version,
        [string]$Arch,
        [string]$BaseUrl,
        [string]$ChecksumPath,
        [string]$TempDir
    )

    $VersionNoV = $Version.TrimStart("v")
    $VoiceRuntimeArtifact = "roboticus-voice-piper-$VersionNoV-windows-$Arch.zip"
    $voiceRuntimeArchive = Join-Path $TempDir $VoiceRuntimeArtifact
    $voiceRuntimeRoot = Join-Path $env:USERPROFILE ".roboticus"

    Write-Step "Installing bundled Piper voice runtime"
    Invoke-RoboticusDownload -Uri "$BaseUrl/$VoiceRuntimeArtifact" -OutFile $voiceRuntimeArchive
    $expectedHash = Get-ExpectedChecksum -ChecksumFile $ChecksumPath -ArtifactName $VoiceRuntimeArtifact
    Test-Checksum -FilePath $voiceRuntimeArchive -ExpectedHash $expectedHash

    if (-not (Test-Path $voiceRuntimeRoot)) {
        New-Item -ItemType Directory -Path $voiceRuntimeRoot -Force | Out-Null
    }
    Expand-Archive -Path $voiceRuntimeArchive -DestinationPath $voiceRuntimeRoot -Force
    Write-Ok "Voice runtime installed"
}

function Install-EmbedderRuntime {
    param(
        [string]$Version,
        [string]$Arch,
        [string]$BaseUrl,
        [string]$ChecksumPath,
        [string]$TempDir
    )

    $VersionNoV = $Version.TrimStart("v")
    $EmbedderArtifact = "roboticus-embedder-$VersionNoV-windows-$Arch.zip"
    $embedderArchive = Join-Path $TempDir $EmbedderArtifact
    # The archive's bin/ must land at ~\.roboticus\embedder\bin (matches
    # internal/llm.SidecarBinaryPath), so extract into the embedder subdir.
    $embedderRoot = Join-Path $env:USERPROFILE ".roboticus\embedder"

    Write-Step "Installing bundled embedder sidecar runtime"
    Invoke-RoboticusDownload -Uri "$BaseUrl/$EmbedderArtifact" -OutFile $embedderArchive
    $expectedHash = Get-ExpectedChecksum -ChecksumFile $ChecksumPath -ArtifactName $EmbedderArtifact
    Test-Checksum -FilePath $embedderArchive -ExpectedHash $expectedHash

    if (-not (Test-Path $embedderRoot)) {
        New-Item -ItemType Directory -Path $embedderRoot -Force | Out-Null
    }
    Expand-Archive -Path $embedderArchive -DestinationPath $embedderRoot -Force
    Write-Ok "Embedder runtime installed"
}

# Main install flow.
$Arch = Get-Platform
$Artifact = "roboticus-windows-${Arch}.exe"

Write-Step "Detected platform: windows/$Arch"

# Determine version.
if (-not $Version) {
    Write-Step "Fetching latest version"
    $Version = Get-LatestVersion
}

if (-not $Version) {
    Write-Error "Failed to determine version."
    exit 1
}
Write-Section "Installing roboticus $Version"

$BaseUrl = "https://github.com/$Repo/releases/download/$Version"
$TempDir = Join-Path ([System.IO.Path]::GetTempPath()) "roboticus-install-$(Get-Random)"
New-Item -ItemType Directory -Path $TempDir -Force | Out-Null

try {
    # Download binary.
    Write-Step "Downloading $Artifact"
    $binaryPath = Join-Path $TempDir $Artifact
    Invoke-RoboticusDownload -Uri "$BaseUrl/$Artifact" -OutFile $binaryPath

    # Download checksums.
    Write-Step "Downloading SHA256SUMS.txt"
    $checksumPath = Join-Path $TempDir "SHA256SUMS.txt"
    Invoke-RoboticusDownload -Uri "$BaseUrl/SHA256SUMS.txt" -OutFile $checksumPath

    # Verify checksum.
    $expectedHash = Get-ExpectedChecksum -ChecksumFile $checksumPath -ArtifactName $Artifact
    Write-Step "Verifying checksum"
    Test-Checksum -FilePath $binaryPath -ExpectedHash $expectedHash
    Write-Ok "Checksum verified"

    # Install.
    if (-not (Test-Path $InstallDir)) {
        New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    }
    $destPath = Join-Path $InstallDir $BinaryName
    Copy-Item -Path $binaryPath -Destination $destPath -Force

    # Add to PATH.
    Add-ToPath -Dir $InstallDir

    Write-Host ""
    Write-Ok "roboticus installed to $destPath"
    & $destPath version

    Install-VoiceRuntime -Version $Version -Arch $Arch -BaseUrl $BaseUrl -ChecksumPath $checksumPath -TempDir $TempDir
    Install-EmbedderRuntime -Version $Version -Arch $Arch -BaseUrl $BaseUrl -ChecksumPath $checksumPath -TempDir $TempDir
}
finally {
    Remove-Item -Path $TempDir -Recurse -Force -ErrorAction SilentlyContinue
}
