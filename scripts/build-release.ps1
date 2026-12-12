param(
    [string]$Version = "1.4.0"
)

$ErrorActionPreference = "Stop"

function Invoke-Checked {
    param(
        [string]$Description,
        [scriptblock]$Action
    )
    Write-Host "==> $Description" -ForegroundColor Cyan
    & $Action
    if ($LASTEXITCODE -ne 0) {
        throw "Failed: $Description (exit code $LASTEXITCODE)"
    }
}

$RepoRoot = Split-Path -Parent $PSScriptRoot
Push-Location $RepoRoot
try {
    # Ensure Node.js LTS is reachable when installed under standard Program Files path.
    $nodeDir = "C:\Program Files\nodejs"
    if ((Test-Path $nodeDir) -and ($env:Path -notlike "*$nodeDir*")) {
        $env:Path = "$nodeDir;" + $env:Path
    }

    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"

    $binDir = Join-Path $RepoRoot "bin"
    $releaseDir = Join-Path $RepoRoot "release"
    New-Item -ItemType Directory -Force -Path $binDir | Out-Null
    New-Item -ItemType Directory -Force -Path $releaseDir | Out-Null

    # 1. Ensure icons & Windows .syso resources are up to date
    if (-not (Test-Path (Join-Path $RepoRoot "assets\nexora.ico"))) {
        Invoke-Checked "Generate multi-res brand icons" {
            go run .\scripts\gen_icon.go
        }
    }
    if ((-not (Test-Path (Join-Path $RepoRoot "cmd\nexora\rsrc_windows_amd64.syso"))) -or
        (-not (Test-Path (Join-Path $RepoRoot "cmd\nexora-gui\rsrc_windows_amd64.syso")))) {
        Invoke-Checked "Generate Windows .syso resources via go-winres" {
            go run github.com/tc-hib/go-winres@latest make --in winres\winres.json --out cmd\nexora\rsrc --arch amd64 --product-version "$Version.0" --file-version "$Version.0"
            if ($LASTEXITCODE -ne 0) { return }
            go run github.com/tc-hib/go-winres@latest make --in winres\winres-gui.json --out cmd\nexora-gui\rsrc --arch amd64 --product-version "$Version.0" --file-version "$Version.0"
        }
    }

    # 2. Build embedded React + Tailwind Desktop UI
    Push-Location (Join-Path $RepoRoot "web")
    try {
        if (-not (Test-Path "node_modules")) {
            Invoke-Checked "Install web UI npm dependencies" { npm ci }
        }
        Invoke-Checked "Build embedded Desktop UI" { npm run build }
    } finally {
        Pop-Location
    }

    # 3. Build Manifest V3 Browser Extensions & verify Chrome Web Store policy compliance
    $extRoot = Join-Path $RepoRoot "extensions\browser"
    Push-Location $extRoot
    try {
        if (-not (Test-Path "node_modules")) {
            Invoke-Checked "Install browser extension npm dependencies" { npm ci }
        }
        Invoke-Checked "Build Chrome/Edge/Firefox MV3 extension bundles" { npm run build }
    } finally {
        Pop-Location
    }

    Write-Host "==> Verify Chrome Web Store compliance (zero forbidden strings)" -ForegroundColor Cyan
    $scanTargets = @(
        (Join-Path $extRoot "src"),
        (Join-Path $extRoot "manifests"),
        (Join-Path $extRoot "dist"),
        (Join-Path $RepoRoot "docs\PRIVACY_POLICY.md")
    )
    $hits = Get-ChildItem -Path $scanTargets -Recurse -File | Select-String -Pattern "youtube" -CaseSensitive:$false
    if ($hits) {
        $hits | Format-Table Path, LineNumber, Line -AutoSize
        throw "Compliance gate failed: forbidden substring found in extension/privacy files."
    }

    foreach ($browser in @("chrome", "edge", "firefox")) {
        $srcDir = Join-Path $extRoot "dist\$browser"
        $zipOut = Join-Path $releaseDir "nexora-extension-$browser-v$Version.zip"
        if (Test-Path $zipOut) { Remove-Item -Force $zipOut }
        Write-Host "==> Package extension zip: $zipOut" -ForegroundColor Cyan
        Compress-Archive -Path (Join-Path $srcDir "*") -DestinationPath $zipOut -CompressionLevel Optimal
    }

    # 4. Build stripped, reproducible, zero-CGO Windows binaries (NEVER use UPX)
    $cliOut = Join-Path $binDir "nexora.exe"
    $guiOut = Join-Path $binDir "nexora-gui.exe"

    Invoke-Checked "Build bin\nexora.exe (v$Version, CGO_ENABLED=0, -trimpath -s -w)" {
        go build -trimpath -ldflags="-s -w -X main.version=$Version" -o $cliOut .\cmd\nexora
    }

    Invoke-Checked "Build bin\nexora-gui.exe (v$Version, CGO_ENABLED=0, -H=windowsgui -trimpath -s -w)" {
        go build -trimpath -ldflags="-H=windowsgui -s -w -X main.version=$Version" -o $guiOut .\cmd\nexora-gui
    }

    # 5. Package portable Windows x64 ZIP
    $portableZip = Join-Path $releaseDir "nexora-v$Version-windows-amd64-portable.zip"
    if (Test-Path $portableZip) { Remove-Item -Force $portableZip }
    $stageDir = Join-Path $releaseDir "_portable_stage"
    if (Test-Path $stageDir) { Remove-Item -Recurse -Force $stageDir }
    New-Item -ItemType Directory -Force -Path $stageDir | Out-Null
    Copy-Item $cliOut (Join-Path $stageDir "nexora.exe")
    Copy-Item $guiOut (Join-Path $stageDir "nexora-gui.exe")
    Copy-Item (Join-Path $RepoRoot "README.md") (Join-Path $stageDir "README.md")
    Copy-Item (Join-Path $RepoRoot "LICENSE") (Join-Path $stageDir "LICENSE")
    Write-Host "==> Package portable archive: $portableZip" -ForegroundColor Cyan
    Compress-Archive -Path (Join-Path $stageDir "*") -DestinationPath $portableZip -CompressionLevel Optimal
    Remove-Item -Recurse -Force $stageDir

    # 6. Compile per-user Inno Setup Installer when ISCC.exe is installed
    $isccCmd = Get-Command "ISCC.exe" -ErrorAction SilentlyContinue | Select-Object -ExpandProperty Source -First 1
    if (-not $isccCmd) {
        foreach ($candidate in @(
            "${env:ProgramFiles(x86)}\Inno Setup 6\ISCC.exe",
            "${env:ProgramFiles}\Inno Setup 6\ISCC.exe",
            "$env:LOCALAPPDATA\Programs\Inno Setup 6\ISCC.exe"
        )) {
            if ($candidate -and (Test-Path $candidate)) {
                $isccCmd = $candidate
                break
            }
        }
    }
    if ($isccCmd) {
        Invoke-Checked "Compile Inno Setup installer via $isccCmd" {
            & $isccCmd "/DMyAppVersion=$Version" (Join-Path $RepoRoot "installer\nexora.iss")
        }
    } else {
        Write-Host "==> Notice: ISCC.exe (Inno Setup 6) not installed locally; skipping setup .exe (built automatically in GitHub Actions release workflow)." -ForegroundColor Yellow
    }

    # 7. Generate SHA256SUMS.txt covering release artifacts & built executables
    $sumsPath = Join-Path $releaseDir "SHA256SUMS.txt"
    $hashLines = New-Object System.Collections.Generic.List[string]
    $releaseFiles = Get-ChildItem -Path $releaseDir -File | Where-Object { $_.Name -ne "SHA256SUMS.txt" } | Sort-Object Name
    foreach ($f in $releaseFiles) {
        $h = (Get-FileHash -Algorithm SHA256 -Path $f.FullName).Hash.ToLowerInvariant()
        $hashLines.Add("$h  $($f.Name)")
    }
    foreach ($binFile in @($cliOut, $guiOut)) {
        $item = Get-Item $binFile
        $h = (Get-FileHash -Algorithm SHA256 -Path $item.FullName).Hash.ToLowerInvariant()
        $hashLines.Add("$h  bin/$($item.Name)")
    }
    [System.IO.File]::WriteAllLines($sumsPath, $hashLines, (New-Object System.Text.UTF8Encoding($false)))

    Write-Host "`nRelease build complete (v$Version):" -ForegroundColor Green
    Get-Item $cliOut, $guiOut | Select-Object Name, @{N='MB';E={[math]::Round($_.Length/1MB,2)}}, Length | Format-Table -AutoSize
    Get-ChildItem $releaseDir -File | Select-Object Name, @{N='MB';E={[math]::Round($_.Length/1MB,2)}}, Length | Format-Table -AutoSize
} finally {
    Pop-Location
}
