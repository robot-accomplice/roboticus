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

$Repo = "Outrider-Labs/kopos-engine"
$BinaryName = "roboticus.exe"

# Track whether the operator pinned -InstallDir. Only when they did NOT do we
# let an existing on-PATH roboticus override the default location (F9), so an
# explicit -InstallDir is always honored verbatim.
$InstallDirExplicit = [bool]$InstallDir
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

function Resolve-ExistingInstallDir {
    # F9: if a roboticus is already on PATH, return the directory of the real
    # binary (following an absolute symlink) so we install IN PLACE — matching
    # `roboticus upgrade all`, which replaces os.Executable() wherever it lives.
    # Installing to a second location instead would let the two shadow each
    # other on PATH (the installer would silently update the wrong copy).
    $existing = Get-Command roboticus -ErrorAction SilentlyContinue
    if (-not $existing -or -not $existing.Source) { return $null }
    $target = $existing.Source
    try {
        $item = Get-Item $target -ErrorAction SilentlyContinue
        if ($item -and $item.LinkType -eq "SymbolicLink" -and $item.Target) {
            $lt = $item.Target; if ($lt -is [array]) { $lt = $lt[0] }
            if ([System.IO.Path]::IsPathRooted($lt)) { $target = $lt }
        }
    } catch { }
    # Only trust an on-PATH match that is actually roboticus.exe — a .ps1/.cmd/.bat
    # shim's directory is not a valid binary install target, and copying the exe
    # there would be the same silent wrong-directory write this guards against.
    if ([System.IO.Path]::GetFileName($target).ToLower() -ne $BinaryName.ToLower()) { return $null }
    return (Split-Path -Parent $target)
}

function Get-FreshUserMachinePath {
    # Rebuild PATH as a NEW shell would see it — registry Machine then User —
    # NOT the in-process $env:Path we appended to in Add-ToPath (that mutation
    # would falsely satisfy the shadow check for the current process only).
    $m = [Environment]::GetEnvironmentVariable("Path", "Machine")
    $u = [Environment]::GetEnvironmentVariable("Path", "User")
    return (@($m, $u) | Where-Object { $_ }) -join ";"
}

function Test-PathShadowing {
    param([string]$InstalledExe)
    # F9: verify `roboticus` in a FRESH shell resolves to the binary we just
    # installed. If an earlier PATH entry shadows it, warn loudly with both
    # paths instead of printing a bare success the operator will misread.
    $target = $InstalledExe.TrimEnd("\").ToLower()
    foreach ($dir in (Get-FreshUserMachinePath).Split(";")) {
        $d = $dir.Trim(); if (-not $d) { continue }
        $cand = Join-Path $d "roboticus.exe"
        if (Test-Path $cand) {
            if ($cand.TrimEnd("\").ToLower() -ne $target) {
                Write-WarnLine "PATH shadow: a new shell will run '$cand', not the just-installed '$InstalledExe'."
                Write-WarnLine "Remove or update the shadowing binary (e.g. an old 'go install' copy) so 'roboticus' resolves to the managed install."
            }
            return
        }
    }
}

function Stop-RoboticusIfRunning {
    # F9/F11: a running daemon locks its OWN binary (blocking an in-place
    # replace) AND, via its embedder/voice sidecars, the bundled-runtime DLLs.
    # Quiesce it before we overwrite either. Returns $true if it stopped
    # something (so the caller can advise restarting). PowerShell can't reach
    # the Go sidecar-quiesce control channel, so this is a coarse full stop.
    $svc = Get-Service roboticus -ErrorAction SilentlyContinue
    if ($svc -and $svc.Status -eq "Running") {
        Write-Step "Stopping roboticus service so files can be replaced"
        try { Stop-Service roboticus -Force -ErrorAction Stop; Start-Sleep -Seconds 2; return $true } catch { Write-WarnLine "Could not stop the roboticus service: $($_.Exception.Message)" }
    }
    if (Get-Process roboticus -ErrorAction SilentlyContinue) {
        $cmd = Get-Command roboticus -ErrorAction SilentlyContinue
        if ($cmd -and $cmd.Source) {
            Write-Step "Stopping roboticus so files can be replaced"
            try { & $cmd.Source daemon stop 2>$null | Out-Null } catch { Write-WarnLine "Could not stop the roboticus daemon: $($_.Exception.Message)" }
            Start-Sleep -Seconds 2
            return $true
        }
    }
    return $false
}

function Expand-RuntimeArchive {
    param([string]$Archive, [string]$Destination, [string]$Label)
    # F11: retry on file-in-use (a lingering sidecar may still hold a DLL) and
    # NEVER hard-abort the whole install — the binary + PATH are already done.
    # A stale runtime is recoverable by re-running; a thrown install is not.
    $delay = 2
    for ($attempt = 1; $attempt -le 4; $attempt++) {
        try {
            Expand-Archive -Path $Archive -DestinationPath $Destination -Force -ErrorAction Stop
            return $true
        }
        catch {
            if ($attempt -ge 4) {
                Write-WarnLine "$Label runtime extract failed (a file is in use): $($_.Exception.Message)"
                Write-WarnLine "Stop roboticus ('roboticus daemon stop') and re-run the installer to finish the $Label runtime. The binary itself is installed."
                return $false
            }
            Write-WarnLine "$Label runtime extract blocked (in use); retrying in ${delay}s..."
            Start-Sleep -Seconds $delay
            $delay *= 2
        }
    }
    return $false
}

function Write-InstallMarker {
    param([string]$BinaryPath)
    # F10: record where the managed binary landed so the service registration and the
    # self-updater resolve the SAME path via core.ManagedBinaryPath (~/.roboticus/
    # install_path.json). Best-effort — like the bundled runtimes, a marker-write failure
    # must NOT abort an already-successful binary install (the reader falls back to
    # os.Executable() without it). Write UTF-8 WITHOUT a BOM: Go's json.Unmarshal does not
    # strip a BOM and would reject the file, silently disabling the marker.
    try {
        $markerDir = Join-Path $env:USERPROFILE ".roboticus"
        if (-not (Test-Path $markerDir)) { New-Item -ItemType Directory -Path $markerDir -Force | Out-Null }
        $marker = Join-Path $markerDir "install_path.json"
        $json = (@{ path = $BinaryPath } | ConvertTo-Json -Compress)
        [System.IO.File]::WriteAllText($marker, $json, (New-Object System.Text.UTF8Encoding($false)))
        Write-Ok "Recorded managed binary path"
    }
    catch {
        Write-WarnLine "Could not record managed binary path (non-fatal): $($_.Exception.Message)"
    }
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
    if (Expand-RuntimeArchive -Archive $voiceRuntimeArchive -Destination $voiceRuntimeRoot -Label "voice") {
        Write-Ok "Voice runtime installed"
    }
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
    if (Expand-RuntimeArchive -Archive $embedderArchive -Destination $embedderRoot -Label "embedder") {
        Write-Ok "Embedder runtime installed"
    }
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

    # F9: unless the operator pinned -InstallDir, install over any roboticus
    # already on PATH so the installer and `roboticus upgrade all` never target
    # two locations that shadow each other on PATH.
    if (-not $InstallDirExplicit) {
        $existingDir = Resolve-ExistingInstallDir
        if ($existingDir -and ($existingDir.TrimEnd("\").ToLower() -ne $InstallDir.TrimEnd("\").ToLower())) {
            $InstallDir = $existingDir
            Write-Step "Found existing roboticus on PATH; installing in place at $InstallDir (matches 'roboticus upgrade all')"
        }
    }

    # Install.
    if (-not (Test-Path $InstallDir)) {
        New-Item -ItemType Directory -Path $InstallDir -Force | Out-Null
    }
    $destPath = Join-Path $InstallDir $BinaryName
    # F9/F11: stop a running daemon before overwriting the binary (an in-place
    # upgrade would otherwise fail on the locked .exe) or the sidecar-locked
    # runtime DLLs.
    $stoppedDaemon = Stop-RoboticusIfRunning
    Copy-Item -Path $binaryPath -Destination $destPath -Force

    # Add to PATH.
    Add-ToPath -Dir $InstallDir

    Write-Host ""
    Write-Ok "roboticus installed to $destPath"
    & $destPath version
    Test-PathShadowing -InstalledExe $destPath
    Write-InstallMarker -BinaryPath $destPath

    # F11: runtime refresh is opportunistic — a failure warns but does NOT abort
    # the (already-completed) binary install. The daemon was quiesced before the
    # binary copy, so its sidecar DLL locks are released; any lingering ORPHAN
    # sidecar is absorbed by Expand-RuntimeArchive's retry-then-warn.
    try {
        Install-VoiceRuntime -Version $Version -Arch $Arch -BaseUrl $BaseUrl -ChecksumPath $checksumPath -TempDir $TempDir
        Install-EmbedderRuntime -Version $Version -Arch $Arch -BaseUrl $BaseUrl -ChecksumPath $checksumPath -TempDir $TempDir
    }
    catch {
        Write-WarnLine "Bundled runtime install did not complete: $($_.Exception.Message)"
        Write-WarnLine "The roboticus binary is installed. Re-run the installer (with roboticus stopped) to finish the runtimes."
    }

    if ($stoppedDaemon) {
        Write-Step "roboticus was stopped for the upgrade; restart it with 'roboticus daemon start'"
    }
}
finally {
    Remove-Item -Path $TempDir -Recurse -Force -ErrorAction SilentlyContinue
}
