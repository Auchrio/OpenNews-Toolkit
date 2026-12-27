#Requires -Version 5.1
<#
.SYNOPSIS
Cross-compiles onkit for all major platforms and architectures into dist/.

.DESCRIPTION
Builds static (CGO_ENABLED=0) binaries for Linux, macOS, and Windows and
writes SHA256SUMS.txt alongside them. The version is stamped into the binary
via -ldflags "-X main.cliVersion=...".

The version defaults to `git describe --tags --always --dirty` (falling back
to 0.1.0 when git is unavailable).

.PARAMETER Version
Version string to stamp into the binaries and use in artifact names.

.PARAMETER OutputDir
Output directory (default: <repo>/dist).
#>
[CmdletBinding()]
param(
    [string]$Version = '',
    [string]$OutputDir = ''
)

$ErrorActionPreference = 'Stop'

$repoRoot = Split-Path -Parent $PSScriptRoot
if ([string]::IsNullOrWhiteSpace($OutputDir)) {
    $OutputDir = Join-Path $repoRoot 'dist'
} elseif (-not [System.IO.Path]::IsPathRooted($OutputDir)) {
    $OutputDir = Join-Path $repoRoot $OutputDir
}

if ([string]::IsNullOrWhiteSpace($Version)) {
    $git = Get-Command git -ErrorAction SilentlyContinue
    if ($git) {
        $described = & git -C $repoRoot describe --tags --always --dirty 2>$null
        if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($described)) {
            $Version = ($described | Select-Object -First 1).Trim()
        }
    }
    if ([string]::IsNullOrWhiteSpace($Version)) {
        $Version = '0.1.0'
    }
}

# Keep artifact names filesystem-safe.
$safeVersion = ($Version -replace '[^A-Za-z0-9._+-]', '-').Trim('-')
if ([string]::IsNullOrWhiteSpace($safeVersion)) {
    $safeVersion = 'dev'
}

if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
    throw 'go was not found in PATH'
}

$targets = @(
    @{ OS = 'linux';   Arch = 'amd64'; Arm = ''  },
    @{ OS = 'linux';   Arch = 'arm64'; Arm = ''  },
    @{ OS = 'linux';   Arch = 'arm';   Arm = '7' },
    @{ OS = 'linux';   Arch = '386';   Arm = ''  },
    @{ OS = 'darwin';  Arch = 'amd64'; Arm = ''  },
    @{ OS = 'darwin';  Arch = 'arm64'; Arm = ''  },
    @{ OS = 'windows'; Arch = 'amd64'; Arm = ''  },
    @{ OS = 'windows'; Arch = 'arm64'; Arm = ''  },
    @{ OS = 'windows'; Arch = '386';   Arm = ''  }
)

if (Test-Path $OutputDir) {
    Remove-Item -Recurse -Force $OutputDir
}
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null

$savedEnv = @{
    GOOS        = $env:GOOS
    GOARCH      = $env:GOARCH
    GOARM       = $env:GOARM
    CGO_ENABLED = $env:CGO_ENABLED
}

$results = New-Object System.Collections.ArrayList
$sumLines = New-Object System.Collections.ArrayList

try {
    $env:CGO_ENABLED = '0'
    $ldflags = "-s -w -X main.cliVersion=$safeVersion"

    foreach ($target in $targets) {
        $os = $target.OS
        $arch = $target.Arch
        $arm = $target.Arm

        $platformArch = $arch
        if ($arm) {
            $platformArch = "${arch}v${arm}"
        }
        $ext = ''
        if ($os -eq 'windows') {
            $ext = '.exe'
        }
        $fileName = "onkit_${safeVersion}_${os}_${platformArch}${ext}"
        $outPath = Join-Path $OutputDir $fileName

        $env:GOOS = $os
        $env:GOARCH = $arch
        if ($arm) {
            $env:GOARM = $arm
        } else {
            Remove-Item Env:GOARM -ErrorAction SilentlyContinue
        }

        Write-Host ("Building {0}/{1} -> {2}" -f $os, $platformArch, $fileName)
        $buildArgs = @('build', '-trimpath', "-ldflags=$ldflags", '-o', $outPath, './cmd/onkit')
        Push-Location $repoRoot
        try {
            & go @buildArgs
            if ($LASTEXITCODE -ne 0) {
                throw "go build failed for ${os}/${platformArch} (exit $LASTEXITCODE)"
            }
        } finally {
            Pop-Location
        }

        if (-not (Test-Path $outPath)) {
            throw "expected output $outPath was not produced"
        }
        $info = Get-Item $outPath
        $hash = (Get-FileHash -Algorithm SHA256 -Path $outPath).Hash.ToLowerInvariant()
        [void]$results.Add([pscustomobject]@{
            Target = "${os}/${platformArch}"
            File   = $fileName
            SizeMB = [math]::Round($info.Length / 1MB, 2)
            SHA256 = $hash
        })
        [void]$sumLines.Add("${hash}  ${fileName}")
    }
} finally {
    foreach ($key in @('GOOS', 'GOARCH', 'GOARM', 'CGO_ENABLED')) {
        $value = $savedEnv[$key]
        if ($null -eq $value) {
            Remove-Item "Env:$key" -ErrorAction SilentlyContinue
        } else {
            Set-Item "Env:$key" $value
        }
    }
}

$sumsPath = Join-Path $OutputDir 'SHA256SUMS.txt'
Set-Content -Path $sumsPath -Value $sumLines -Encoding ASCII

Write-Host ''
$results | Format-Table -AutoSize Target, File, SizeMB
Write-Host ("Built {0} artifacts for version {1} in {2}" -f $results.Count, $safeVersion, $OutputDir)
Write-Host ("Checksums: {0}" -f $sumsPath)
