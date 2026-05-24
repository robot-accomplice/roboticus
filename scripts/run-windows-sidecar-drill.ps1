param(
  [ValidateSet("Auto", "Natural", "Synthetic")]
  [string]$Mode = "Auto",
  [switch]$AllowSynthetic,
  [switch]$KeepEvidenceDirectory,
  [string]$RoboticusPath = "",
  [string]$EvidenceRoot = ""
)

$ErrorActionPreference = "Stop"

function Write-Step {
  param([string]$Message)
  Write-Host ""
  Write-Host "==> $Message"
}

function Invoke-CapturedCommand {
  param(
    [string]$Label,
    [string]$Path,
    [scriptblock]$Command
  )

  Write-Step $Label
  & $Command 2>&1 | Tee-Object -FilePath $Path
  $exit = $LASTEXITCODE
  if ($null -eq $exit) {
    $exit = 0
  }
  "ExitCode: $exit" | Tee-Object -FilePath $Path -Append | Out-Null
  return $exit
}

function Read-TextOrEmpty {
  param([string]$Path)
  if (Test-Path -LiteralPath $Path) {
    return Get-Content -LiteralPath $Path -Raw
  }
  return ""
}

function Resolve-RepoRoot {
  $gitRoot = ""
  try {
    $gitRoot = (& git rev-parse --show-toplevel 2>$null)
  } catch {
    $gitRoot = ""
  }
  if (-not [string]::IsNullOrWhiteSpace($gitRoot)) {
    return $gitRoot.Trim()
  }

  $repoMain = Join-Path $PWD "main.go"
  $repoMod = Join-Path $PWD "go.mod"
  if ((Test-Path -LiteralPath $repoMain) -and (Test-Path -LiteralPath $repoMod)) {
    return $PWD.Path
  }

  return ""
}

function Assert-SafeEvidenceRoot {
  param(
    [string]$Path,
    [string]$RepoRoot
  )

  $fullPath = [System.IO.Path]::GetFullPath($Path)
  $fullRepo = ""
  if (-not [string]::IsNullOrWhiteSpace($RepoRoot)) {
    $fullRepo = [System.IO.Path]::GetFullPath($RepoRoot)
  }

  if ([string]::IsNullOrWhiteSpace($fullPath) -or $fullPath.Length -lt 12) {
    throw "Refusing unsafe evidence root: $Path"
  }
  if (-not [string]::IsNullOrWhiteSpace($fullRepo) -and $fullPath.TrimEnd('\') -eq $fullRepo.TrimEnd('\')) {
    throw "Refusing to use repository root as evidence root: $Path"
  }
  if ($fullPath -match '^[A-Za-z]:\\$') {
    throw "Refusing to use drive root as evidence root: $Path"
  }
}

function Resolve-RoboticusProofBinary {
  param(
    [string]$RequestedPath,
    [string]$EvidenceRoot,
    [string]$RepoRoot
  )

  if (-not [string]::IsNullOrWhiteSpace($RequestedPath)) {
    $cmd = Get-Command $RequestedPath
    return [pscustomobject]@{
      Path = $cmd.Source
      Source = "explicit"
      BuiltFromCheckout = $false
      RepoRoot = $RepoRoot
    }
  }

  if ([string]::IsNullOrWhiteSpace($RepoRoot)) {
    throw "No repository root detected. Run this script from the Roboticus checkout or pass -RoboticusPath explicitly."
  }

  $repoMain = Join-Path $RepoRoot "main.go"
  $repoMod = Join-Path $RepoRoot "go.mod"
  if ((Test-Path -LiteralPath $repoMain) -and (Test-Path -LiteralPath $repoMod)) {
    $proofBinDir = Join-Path $EvidenceRoot "bin"
    New-Item -ItemType Directory -Force -Path $proofBinDir | Out-Null
    $proofBin = Join-Path $proofBinDir "roboticus.exe"
    Write-Step "Building current checkout proof binary"
    & go build -o $proofBin $RepoRoot
    if ($LASTEXITCODE -ne 0) {
      throw "go build failed for current checkout proof binary"
    }
    return [pscustomobject]@{
      Path = (Get-Command $proofBin).Source
      Source = "checkout-build"
      BuiltFromCheckout = $true
      RepoRoot = $RepoRoot
    }
  }

  throw "Repository root $RepoRoot does not look like a Roboticus checkout. Pass -RoboticusPath explicitly only for an installed test binary."
}

function Test-BlockedOutputShape {
  param(
    [string]$Text,
    [string]$SidecarPath
  )

  $errors = New-Object System.Collections.Generic.List[string]
  $manualCount = ([regex]::Matches($Text, "Repair: stale_sidecars needs manual action")).Count
  if ($manualCount -lt 1) {
    $errors.Add("expected stale_sidecars manual-action output")
  }
  if ($manualCount -gt 1) {
    $errors.Add("stale_sidecars manual-action output repeated $manualCount times")
  }
  if (-not $Text.Contains("Stop Roboticus and rerun ``roboticus upgrade all``") -and -not $Text.Contains("Stop Roboticus, then run in an elevated PowerShell")) {
    $errors.Add("missing stop/rerun guidance")
  }
  if (-not $Text.Contains("Repair command: Stop Roboticus, then run in an elevated PowerShell: Remove-Item")) {
    $errors.Add("missing elevated PowerShell fallback command")
  }
  if (-not $Text.Contains($SidecarPath)) {
    $errors.Add("blocked output does not name sidecar path: $SidecarPath")
  }
  return $errors
}

if ($env:OS -ne "Windows_NT") {
  throw "This drill must run on Windows."
}

$RunId = [guid]::NewGuid().ToString()
$RepoRoot = Resolve-RepoRoot
if ([string]::IsNullOrWhiteSpace($EvidenceRoot)) {
  $EvidenceRoot = Join-Path $PWD "roboticus-v1.1.0-windows-sidecar-evidence"
}
Assert-SafeEvidenceRoot $EvidenceRoot $RepoRoot
if (Test-Path -LiteralPath $EvidenceRoot) {
  Remove-Item -LiteralPath $EvidenceRoot -Recurse -Force
}
New-Item -ItemType Directory -Force -Path $EvidenceRoot | Out-Null

$Before = Join-Path $EvidenceRoot "roboticus-upgrade-sidecar-before.txt"
$AfterStop = Join-Path $EvidenceRoot "roboticus-upgrade-sidecar-after-stop.txt"
$Final = Join-Path $EvidenceRoot "roboticus-upgrade-sidecar-final-check.txt"
$Meta = Join-Path $EvidenceRoot "roboticus-windows-sidecar-meta.txt"
$Summary = Join-Path $EvidenceRoot "roboticus-windows-sidecar-summary.txt"

$ProofBinary = Resolve-RoboticusProofBinary $RoboticusPath $EvidenceRoot $RepoRoot
$RoboticusPath = $ProofBinary.Path

$InstallDir = Split-Path -Parent $RoboticusPath
$Sidecar = Join-Path $InstallDir "roboticus.exe.old"
$sidecarExistsBefore = Test-Path -LiteralPath $Sidecar

$selectedMode = $Mode
if ($Mode -eq "Auto") {
  if ($sidecarExistsBefore) {
    $selectedMode = "Natural"
  } else {
    $selectedMode = "Synthetic"
  }
}

if ($selectedMode -eq "Synthetic" -and -not $AllowSynthetic) {
  @(
    "Selected mode: $selectedMode"
    "Synthetic sidecar creation is disabled by default."
    "Rerun with -AllowSynthetic only against a non-production Windows test install."
  ) | Set-Content -LiteralPath $Summary -Encoding ASCII
  throw "No natural sidecar exists. Rerun with -AllowSynthetic only against a non-production Windows test install."
}

@(
  "Run ID: $RunId"
  "Script path: $PSCommandPath"
  "Working directory: $($PWD.Path)"
  "Repository root: $RepoRoot"
  "Proof binary source: $($ProofBinary.Source)"
  "Proof binary built from checkout: $($ProofBinary.BuiltFromCheckout)"
  "Roboticus command: $RoboticusPath"
  "Install dir: $InstallDir"
  "Sidecar path: $Sidecar"
  "Sidecar existed before: $sidecarExistsBefore"
  "Requested mode: $Mode"
  "Selected mode: $selectedMode"
  "Windows: $([System.Environment]::OSVersion.VersionString)"
  "PowerShell: $($PSVersionTable.PSVersion)"
  "Version:"
) | Tee-Object -FilePath $Meta | Out-Null
& $RoboticusPath version 2>&1 | Tee-Object -FilePath $Meta -Append | Out-Null
"Git commit:" | Tee-Object -FilePath $Meta -Append | Out-Null
if (-not [string]::IsNullOrWhiteSpace($RepoRoot)) {
  git -C $RepoRoot rev-parse HEAD 2>&1 | Tee-Object -FilePath $Meta -Append | Out-Null
} else {
  "unknown (no repository root detected)" | Tee-Object -FilePath $Meta -Append | Out-Null
}

$hadFailure = $false
$failureReasons = New-Object System.Collections.Generic.List[string]
$lock = $null

try {
  if ($selectedMode -eq "Synthetic") {
    Write-Step "Stopping daemon before synthetic sidecar setup"
    & $RoboticusPath daemon stop 2>&1 | Tee-Object -FilePath $Meta -Append | Out-Null

    "synthetic stale sidecar for v1.1.0 drill" | Set-Content -LiteralPath $Sidecar -Encoding ASCII
    $lock = [System.IO.File]::Open($Sidecar, [System.IO.FileMode]::Open, [System.IO.FileAccess]::ReadWrite, [System.IO.FileShare]::None)

    try {
      [void](Invoke-CapturedCommand "Running upgrade with locked synthetic sidecar" $Before { & $RoboticusPath upgrade all })
    } finally {
      if ($null -ne $lock) {
        $lock.Dispose()
        $lock = $null
      }
    }
  } else {
    Write-Step "Starting daemon for natural sidecar proof"
    & $RoboticusPath daemon start 2>&1 | Tee-Object -FilePath $Meta -Append | Out-Null
    [void](Invoke-CapturedCommand "Running upgrade with natural sidecar state" $Before { & $RoboticusPath upgrade all })
  }

  $beforeText = Read-TextOrEmpty $Before
  foreach ($err in (Test-BlockedOutputShape $beforeText $Sidecar)) {
    $failureReasons.Add($err)
  }

  Write-Step "Stopping daemon before rerun"
  & $RoboticusPath daemon stop 2>&1 | Tee-Object -FilePath $AfterStop | Out-Null
  [void](Invoke-CapturedCommand "Rerunning upgrade after daemon stop / lock release" $AfterStop { & $RoboticusPath upgrade all })

  $afterText = Read-TextOrEmpty $AfterStop
  $finalExists = Test-Path -LiteralPath $Sidecar
  $blockedAfter = $afterText.Contains("Repair: stale_sidecars needs manual action")

  @(
    "Run ID: $RunId"
    "Proof binary source: $($ProofBinary.Source)"
    "Proof binary built from checkout: $($ProofBinary.BuiltFromCheckout)"
    "Selected mode: $selectedMode"
    "Sidecar path: $Sidecar"
    "Final sidecar exists: $finalExists"
    "Blocked after rerun: $blockedAfter"
  ) | Tee-Object -FilePath $Final | Out-Null

  if ($finalExists -and -not $blockedAfter) {
    $failureReasons.Add("sidecar still exists after rerun but blocked state was not reported")
  }
  if ($blockedAfter) {
    foreach ($err in (Test-BlockedOutputShape $afterText $Sidecar)) {
      $failureReasons.Add("after rerun: $err")
    }
  }

  if ($failureReasons.Count -gt 0) {
    $hadFailure = $true
  }
} catch {
  $hadFailure = $true
  $failureReasons.Add($_.Exception.Message)
  throw
} finally {
  if ($null -ne $lock) {
    $lock.Dispose()
  }

  $zipPath = "$EvidenceRoot.zip"
  @(
    "Run ID: $RunId"
    "Proof binary source: $($ProofBinary.Source)"
    "Proof binary built from checkout: $($ProofBinary.BuiltFromCheckout)"
    "Mode: $selectedMode"
    "Evidence root: $EvidenceRoot"
    "Evidence bundle: $zipPath"
    "Passed: $(-not $hadFailure)"
    "Failure count: $($failureReasons.Count)"
  ) | Set-Content -LiteralPath $Summary -Encoding ASCII
  foreach ($reason in $failureReasons) {
    "Failure: $reason" | Add-Content -LiteralPath $Summary -Encoding ASCII
  }

  Compress-Archive -Path $EvidenceRoot -DestinationPath $zipPath -Force
  if (-not $KeepEvidenceDirectory) {
    Remove-Item -LiteralPath $EvidenceRoot -Recurse -Force
  }
  Write-Host ""
  Write-Host "Evidence bundle: $zipPath"
  if ($hadFailure) {
    Write-Host "Windows sidecar drill FAILED. See $Summary"
    exit 1
  }
  Write-Host "Windows sidecar drill PASSED. See $Summary"
}
