<#
.SYNOPSIS
Cross-platform Windows PowerShell installer for my-memory-engine (`mem.exe` + `mem-install.exe`).

.EXAMPLE
irm https://raw.githubusercontent.com/atomsbaza/my-memory-engine/main/install.ps1 | iex
#>
param(
    [string]$Version = $env:MEM_VERSION,
    [string]$InstallDir = $(if ($env:MEM_INSTALL_DIR) { $env:MEM_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "my-memory\bin" }),
    [string]$FromDir = $env:MEM_FROM_DIR,
    [switch]$WithInit,
    [switch]$InstallHarnesses,
    [switch]$Uninstall
)

$ErrorActionPreference = "Stop"
$Repo = "atomsbaza/my-memory-engine"

if ($Uninstall) {
    foreach ($bin in @("mem.exe", "mem-install.exe")) {
        $target = Join-Path $InstallDir $bin
        if (Test-Path $target) {
            Remove-Item -Force $target
        }
    }
    Write-Host "Removed mem.exe and mem-install.exe from $InstallDir" -ForegroundColor Green
    return
}

if (-not [Environment]::Is64BitOperatingSystem -or $env:PROCESSOR_ARCHITECTURE -eq "ARM64") {
    throw "Unsupported Windows architecture ($env:PROCESSOR_ARCHITECTURE). Only windows/amd64 binaries are published."
}

$TmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("mem-install-" + [System.Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Force -Path $TmpDir | Out-Null

try {
    if ([string]::IsNullOrWhiteSpace($Version)) {
        if (-not [string]::IsNullOrWhiteSpace($FromDir)) {
            throw "-Version is required when using -FromDir."
        }
        $Release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ "User-Agent" = "my-memory-engine-installer" }
        $Version = $Release.tag_name
        if ([string]::IsNullOrWhiteSpace($Version)) {
            throw "Failed to resolve latest release tag from GitHub."
        }
    }

    $VerNoV = $Version -replace "^v", ""
    $Archive = "mem_${VerNoV}_windows_amd64.zip"
    $ArchivePath = Join-Path $TmpDir $Archive
    $SumsPath = Join-Path $TmpDir "checksums.txt"

    if (-not [string]::IsNullOrWhiteSpace($FromDir)) {
        Copy-Item -Path (Join-Path $FromDir $Archive) -Destination $ArchivePath -Force
        Copy-Item -Path (Join-Path $FromDir "checksums.txt") -Destination $SumsPath -Force
    } else {
        $BaseUrl = "https://github.com/$Repo/releases/download/$Version"
        Write-Host "Downloading $Archive ($Version)..." -ForegroundColor Cyan
        Invoke-WebRequest -Uri "$BaseUrl/$Archive" -OutFile $ArchivePath
        Invoke-WebRequest -Uri "$BaseUrl/checksums.txt" -OutFile $SumsPath
    }

    $ExpectedLine = Get-Content -Path $SumsPath | Where-Object { $_ -match "\s+(\./)?$([regex]::Escape($Archive))$" } | Select-Object -First 1
    if (-not $ExpectedLine) {
        throw "Checksum entry for $Archive not found in checksums.txt"
    }
    $ExpectedSum = ($ExpectedLine -split "\s+")[0].ToLowerInvariant()
    $ActualSum = (Get-FileHash -Path $ArchivePath -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($ActualSum -ne $ExpectedSum) {
        throw "Checksum mismatch for $Archive (expected $ExpectedSum, got $ActualSum)"
    }

    $ExtractDir = Join-Path $TmpDir "extract"
    Expand-Archive -Path $ArchivePath -DestinationPath $ExtractDir -Force

    New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
    foreach ($bin in @("mem.exe", "mem-install.exe")) {
        $found = Get-ChildItem -Path $ExtractDir -Filter $bin -Recurse | Select-Object -First 1
        if (-not $found) {
            throw "$bin not found inside $Archive"
        }
        Copy-Item -Path $found.FullName -Destination (Join-Path $InstallDir $bin) -Force
    }

    $UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
    $Parts = @()
    if ($UserPath) {
        $Parts = $UserPath -split ";" | Where-Object { $_ -ne "" }
    }
    if ($Parts -notcontains $InstallDir) {
        $NewPath = (($Parts + $InstallDir) -join ";")
        [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
    }
    if (($env:Path -split ";") -notcontains $InstallDir) {
        $env:Path = "$InstallDir;$env:Path"
    }

    Write-Host "Installed to ${InstallDir}:" -ForegroundColor Green
    & (Join-Path $InstallDir "mem.exe") --version

    if ($WithInit -and -not (Test-Path (Join-Path $HOME "my-memory"))) {
        & (Join-Path $InstallDir "mem.exe") init
    }
    if ($InstallHarnesses) {
        & (Join-Path $InstallDir "mem-install.exe")
    }
}
finally {
    if (Test-Path $TmpDir) {
        Remove-Item -Recurse -Force $TmpDir
    }
}
