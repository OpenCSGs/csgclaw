param(
    [Parameter(Position = 0)]
    [string]$Target = "build"
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$RootDir = Split-Path -Parent $PSScriptRoot

function Get-EnvOrDefault {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Name,
        [Parameter(Mandatory = $true)]
        [AllowEmptyString()]
        [string]$Default
    )

    $value = [Environment]::GetEnvironmentVariable($Name)
    if ([string]::IsNullOrWhiteSpace($value)) {
        return $Default
    }
    return $value
}

function Get-CommandPathOrNull {
    param([Parameter(Mandatory = $true)][string]$Name)
    $cmd = Get-Command $Name -ErrorAction SilentlyContinue
    if ($null -eq $cmd) {
        return $null
    }
    return $cmd.Source
}

function Invoke-Checked {
    param(
        [Parameter(Mandatory = $true)]
        [string]$FilePath,
        [string[]]$Arguments = @(),
        [hashtable]$Env = @{}
    )

    $backup = @{}
    try {
        foreach ($key in $Env.Keys) {
            $existing = [Environment]::GetEnvironmentVariable($key)
            $backup[$key] = $existing
            [Environment]::SetEnvironmentVariable($key, [string]$Env[$key])
        }

        & $FilePath @Arguments
        if ($LASTEXITCODE -ne 0) {
            throw "command failed: $FilePath $($Arguments -join ' ')"
        }
    }
    finally {
        foreach ($key in $Env.Keys) {
            $previous = $backup[$key]
            if ($null -eq $previous) {
                [Environment]::SetEnvironmentVariable($key, $null)
            }
            else {
                [Environment]::SetEnvironmentVariable($key, $previous)
            }
        }
    }
}

function Get-CommandOutput {
    param(
        [Parameter(Mandatory = $true)]
        [string]$FilePath,
        [string[]]$Arguments = @()
    )

    $previousErrorActionPreference = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        $result = & $FilePath @Arguments 2>$null
        if ($LASTEXITCODE -ne 0) {
            return $null
        }
        return (($result | Out-String).Trim())
    }
    finally {
        $ErrorActionPreference = $previousErrorActionPreference
    }
}

function Test-VersionMajorRange {
    param(
        [Parameter(Mandatory = $true)]
        [string]$Version,
        [Parameter(Mandatory = $true)]
        [int]$MinMajor,
        [Parameter(Mandatory = $true)]
        [int]$MaxMajorExclusive
    )

    if ($Version -notmatch '^[vV]?(\d+)(?:\.(\d+))?(?:\.(\d+))?') {
        return $false
    }

    $major = [int]$Matches[1]
    return $major -ge $MinMajor -and $major -lt $MaxMajorExclusive
}

function Test-NodeSupported {
    param([Parameter(Mandatory = $true)][string]$Version)

    if ($Version -notmatch '^[vV]?(\d+)\.(\d+)\.(\d+)') {
        return $false
    }

    $major = [int]$Matches[1]
    $minor = [int]$Matches[2]
    return ($major -eq 22 -and $minor -ge 13) -or $major -eq 23 -or $major -eq 24
}

function Resolve-Version {
    $git = Get-CommandPathOrNull "git"
    if ($null -eq $git) {
        return "dev+local"
    }

    & $git "rev-parse" "--git-dir" *> $null
    if ($LASTEXITCODE -ne 0) {
        return "dev+local"
    }

    $tag = Get-CommandOutput -FilePath $git -Arguments @("describe", "--tags", "--exact-match")
    if (-not [string]::IsNullOrWhiteSpace($tag)) {
        return "$tag+local"
    }

    $tag = Get-CommandOutput -FilePath $git -Arguments @("describe", "--tags", "--always", "--dirty")
    if (-not [string]::IsNullOrWhiteSpace($tag)) {
        return "$tag+local"
    }

    return "dev+local"
}

function Resolve-Commit {
    $git = Get-CommandPathOrNull "git"
    if ($null -eq $git) {
        return "unknown"
    }

    $commit = Get-CommandOutput -FilePath $git -Arguments @("rev-parse", "--short", "HEAD")
    if ([string]::IsNullOrWhiteSpace($commit)) {
        return "unknown"
    }
    return $commit
}

function Resolve-GoEnv {
    param([Parameter(Mandatory = $true)][string]$Name)

    $go = Get-CommandPathOrNull "go"
    if ($null -eq $go) {
        throw "missing required command: go"
    }

    $value = Get-CommandOutput -FilePath $go -Arguments @("env", $Name)
    if ([string]::IsNullOrWhiteSpace($value)) {
        throw "failed to resolve go env $Name"
    }
    return $value
}

function Get-BinaryName {
    param(
        [Parameter(Mandatory = $true)][string]$BaseName,
        [Parameter(Mandatory = $true)][string]$Goos
    )

    if ($Goos -eq "windows") {
        return "$BaseName.exe"
    }
    return $BaseName
}

function Remove-StaleHostBinaries {
    param(
        [Parameter(Mandatory = $true)][string]$Directory,
        [Parameter(Mandatory = $true)][string]$Goos
    )

    $staleNames = if ($Goos -eq "windows") {
        @("csgclaw", "csgclaw-cli")
    }
    else {
        @("csgclaw.exe", "csgclaw-cli.exe")
    }
    foreach ($name in $staleNames) {
        $path = Join-Path $Directory $name
        if (Test-Path -LiteralPath $path -PathType Leaf) {
            Remove-Item -LiteralPath $path -Force
        }
    }
}

function Ensure-Directory {
    param([Parameter(Mandatory = $true)][string]$Path)
    if (-not (Test-Path -LiteralPath $Path)) {
        New-Item -ItemType Directory -Path $Path | Out-Null
    }
}

function Ensure-WebLayout {
    if (-not (Test-Path -LiteralPath $script:WebAppDir -PathType Container)) {
        throw "Web UI source directory is missing: $script:WebAppDir.`nRun the script from the csgclaw repository root, or set WEB_APP_DIR to an absolute path."
    }
    if (-not (Test-Path -LiteralPath (Join-Path $script:WebAppDir "package.json") -PathType Leaf)) {
        throw "Web UI package.json is missing: $(Join-Path $script:WebAppDir 'package.json')."
    }
    $workspaceLock = Join-Path $script:WebAppDir "../../pnpm-lock.yaml"
    if (-not (Test-Path -LiteralPath $workspaceLock -PathType Leaf)) {
        throw "Web UI pnpm lockfile is missing: $workspaceLock. Restore the lockfile before building the Web UI."
    }
}

function Resolve-PnpmRunner {
    $pnpm = Get-CommandPathOrNull "pnpm"
    if ($null -ne $pnpm) {
        $version = Get-CommandOutput -FilePath $pnpm -Arguments @("--version")
        if (-not [string]::IsNullOrWhiteSpace($version) -and (Test-VersionMajorRange -Version $version -MinMajor 9 -MaxMajorExclusive 12)) {
            return @{
                FilePath = $pnpm
                Prefix   = @()
                Version  = $version
            }
        }
    }

    $corepack = Get-CommandPathOrNull "corepack"
    if ($null -ne $corepack) {
        $version = Get-CommandOutput -FilePath $corepack -Arguments @("pnpm", "--version")
        if (-not [string]::IsNullOrWhiteSpace($version) -and (Test-VersionMajorRange -Version $version -MinMajor 9 -MaxMajorExclusive 12)) {
            return @{
                FilePath = $corepack
                Prefix   = @("pnpm")
                Version  = $version
            }
        }
    }

    throw "pnpm >=9 and <12 is required for the Web UI. Install a supported pnpm version, or use Node.js with Corepack."
}

function Assert-WebToolchain {
    param([Parameter(Mandatory = $true)][string]$PnpmWorkingDirectory)

    $node = Get-CommandPathOrNull "node"
    if ($null -eq $node) {
        throw "Node.js >=22.13.0 and <25 is required for the Web UI. Install a supported Node.js version first."
    }

    $nodeVersion = Get-CommandOutput -FilePath $node -Arguments @("--version")
    if ([string]::IsNullOrWhiteSpace($nodeVersion) -or -not (Test-NodeSupported -Version $nodeVersion)) {
        throw "Node.js >=22.13.0 and <25 is required for the Web UI; current node is $nodeVersion."
    }

    Push-Location $PnpmWorkingDirectory
    try {
        $runner = Resolve-PnpmRunner
    }
    finally {
        Pop-Location
    }
    Write-Host "Web toolchain OK: Node.js $nodeVersion, pnpm $($runner.Version)"
    return $runner
}

function Invoke-Pnpm {
    param(
        [Parameter(Mandatory = $true)][string[]]$Arguments,
        [Parameter(Mandatory = $true)][string]$WorkingDirectory,
        [hashtable]$Env = @{}
    )

    Push-Location $WorkingDirectory
    try {
        $runner = Resolve-PnpmRunner
        Invoke-Checked -FilePath $runner.FilePath -Arguments ($runner.Prefix + $Arguments) -Env $Env
    }
    finally {
        Pop-Location
    }
}

function Ensure-WebDeps {
    Ensure-WebLayout
    Assert-WebToolchain -PnpmWorkingDirectory $script:WebAppDir | Out-Null

    $viteUnix = Join-Path $script:WebAppDir "node_modules/.bin/vite"
    $viteWindows = Join-Path $script:WebAppDir "node_modules/.bin/vite.cmd"
    $uiPackage = Join-Path $script:WebAppDir "node_modules/csgclaw-ui/package.json"
    if ((Test-Path -LiteralPath $uiPackage -PathType Leaf) -and
        ((Test-Path -LiteralPath $viteUnix -PathType Leaf) -or (Test-Path -LiteralPath $viteWindows -PathType Leaf))) {
        return
    }

    Write-Host "Web UI dependencies are missing; running web-install before build."
    Invoke-TargetWebInstall
}

function Ensure-DesktopDeps {
    foreach ($file in @("package.json", "pnpm-lock.yaml")) {
        $path = Join-Path $script:DesktopDir $file
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
            throw "Electron Desktop $file is missing: $path."
        }
    }

    Assert-WebToolchain -PnpmWorkingDirectory $script:DesktopDir | Out-Null
    Write-Host "Checking Electron Desktop dependencies..."
    Invoke-Pnpm -WorkingDirectory $script:DesktopDir -Arguments @("install", "--frozen-lockfile")
}

function Invoke-TargetHelp {
    @(
        "scripts\build.cmd build                         - Windows wrapper; same as build with execution-policy bypass"
        "powershell -File scripts/build.ps1 build        - build Web UI, companion host binaries"
        "powershell -File scripts/build.ps1 build-all    - same as build"
        "powershell -File scripts/build.ps1 fmt          - format Go files"
        "powershell -File scripts/build.ps1 test         - run go test ./..."
        "powershell -File scripts/build.ps1 web-install  - install Web UI dependencies"
        "powershell -File scripts/build.ps1 web-dev      - run Vite Web UI dev server"
        "powershell -File scripts/build.ps1 build-web    - build Web UI app into web/static-dist"
        "scripts\build.cmd desktop-package               - build the Windows website package"
        "scripts\build.cmd desktop-msix                  - build the Windows Microsoft Store MSIX package"
        "powershell -File scripts/build.ps1 build-server-bin - build bin/csgclaw, bin/csgclaw-cli, and bundled Codex"
        "powershell -File scripts/build.ps1 run          - build, then run the server"
        "powershell -File scripts/build.ps1 package      - package the current platform"
        "powershell -File scripts/build.ps1 package-all  - build and package current platform artifacts"
        "powershell -File scripts/build.ps1 release      - build the configured cross-platform release bundles"
        "powershell -File scripts/build.ps1 clean        - remove local build outputs"
    ) | ForEach-Object { Write-Host $_ }
}

function Invoke-TargetFmt {
    $gofmt = Get-CommandPathOrNull "gofmt"
    if ($null -eq $gofmt) {
        throw "missing required command: gofmt"
    }

    $files = Get-ChildItem -Path (Join-Path $RootDir "cli"), (Join-Path $RootDir "cmd"), (Join-Path $RootDir "internal"), (Join-Path $RootDir "web") -Recurse -Filter *.go -File |
        ForEach-Object { $_.FullName }

    if ($files.Count -eq 0) {
        return
    }

    Invoke-Checked -FilePath $gofmt -Arguments (@("-w") + $files)
}

function Invoke-TargetTest {
    $go = Get-CommandPathOrNull "go"
    if ($null -eq $go) {
        throw "missing required command: go"
    }

    Invoke-Checked -FilePath $go -Arguments @("test", "./...")
}

function Invoke-TargetCheckWebToolchain {
    Assert-WebToolchain -PnpmWorkingDirectory $script:WebAppDir | Out-Null
}

function Invoke-TargetWebInstall {
    Ensure-WebLayout
    Assert-WebToolchain -PnpmWorkingDirectory $script:WebAppDir | Out-Null
    Write-Host "Installing Web UI dependencies in $script:WebAppDir."
    Write-Host "If this appears stuck on registry downloads, check npm registry network/proxy access."
    Invoke-Pnpm -WorkingDirectory $script:WebAppDir -Arguments @("install", "--frozen-lockfile")
}

function Invoke-TargetWebDev {
    Ensure-WebDeps
    Invoke-Pnpm -WorkingDirectory $script:WebAppDir -Arguments @("dev")
}

function Invoke-TargetBuildWeb {
    param([switch]$Summary)

    if ($Summary) {
        Write-Host "Building Web UI..."
    }
    else {
        Write-Host "Building Web UI into $script:WebStaticDistDir."
    }
    Ensure-WebDeps
    Ensure-Directory -Path $script:WebStaticDistDir
    $arguments = @()
    if ($Summary) {
        $arguments += "--silent"
    }
    $arguments += "build"
    if ($Summary) {
        $arguments += @("--logLevel", "warn")
    }
    Invoke-Pnpm -WorkingDirectory $script:WebAppDir -Arguments $arguments
    $indexPath = Join-Path $script:WebStaticDistDir "index.html"
    if (-not (Test-Path -LiteralPath $indexPath -PathType Leaf)) {
        throw "Web UI build did not produce $indexPath."
    }
    if ($Summary) {
        $files = @(Get-ChildItem -LiteralPath $script:WebStaticDistDir -Recurse -File)
        $totalBytes = ($files | Measure-Object -Property Length -Sum).Sum
        $totalMegabytes = [math]::Round($totalBytes / 1MB, 1)
        Write-Host "Web UI ready: $script:WebStaticDistDir ($($files.Count) files, ${totalMegabytes}M total)."
    }
}

function Invoke-GoBuild {
    param(
        [Parameter(Mandatory = $true)][string]$OutputPath,
        [Parameter(Mandatory = $true)][string]$PackagePath,
        [Parameter(Mandatory = $true)][string]$Ldflags,
        [hashtable]$Env = @{},
        [string]$Tags = "",
        [switch]$Quiet
    )

    $go = Get-CommandPathOrNull "go"
    if ($null -eq $go) {
        throw "missing required command: go"
    }

    $args = @("build")
    if (-not [string]::IsNullOrWhiteSpace($Tags)) {
        $args += @("-tags", $Tags)
    }
    $args += @("-ldflags", $Ldflags, "-o", $OutputPath, $PackagePath)

    if (-not $Quiet) {
        Write-Host "Building $OutputPath from $PackagePath."
    }
    Invoke-Checked -FilePath $go -Arguments $args -Env $Env
}

function Invoke-TargetBuildServerBin {
    Ensure-Directory -Path $script:BinDir
    Remove-StaleHostBinaries -Directory $script:BinDir -Goos $script:TargetOs

    $serverBinary = Join-Path $script:BinDir (Get-BinaryName -BaseName "csgclaw" -Goos $script:TargetOs)
    $cliBinary = Join-Path $script:BinDir (Get-BinaryName -BaseName "csgclaw-cli" -Goos $script:TargetOs)

    Invoke-GoBuild -OutputPath $serverBinary -PackagePath "./cmd/csgclaw" -Ldflags $script:Ldflags
    Invoke-GoBuild -OutputPath $cliBinary -PackagePath "./cmd/csgclaw-cli" -Ldflags $script:CliLdflags -Env @{
        CGO_ENABLED = $script:CgoEnabled
        GOOS        = $script:TargetOs
        GOARCH      = $script:TargetArch
    }
    Fetch-CodexCli -Goos $script:TargetOs -Goarch $script:TargetArch -OutputDir $script:BinDir
    Invoke-Checked -FilePath "go" -Arguments @("run", "./scripts/fetch-rclone/main.go", $script:TargetOs, $script:TargetArch, $script:BinDir)
    Invoke-Checked -FilePath "go" -Arguments @("run", "./scripts/fetch-cua-driver/main.go", $script:TargetOs, $script:TargetArch, $script:BinDir)
}

function Invoke-DesktopBackendBundle {
    param(
        [Parameter(Mandatory = $true)][string]$Goos,
        [Parameter(Mandatory = $true)][string]$Goarch
    )

    $outputRoot = Join-Path (Join-Path (Join-Path $script:DesktopDir "out") "input") "$Goos-$Goarch"
    if (Test-Path -LiteralPath $outputRoot) {
        Remove-Item -LiteralPath $outputRoot -Recurse -Force
    }

    $bundleRoot = Join-Path (Join-Path $outputRoot "backend") "csgclaw"
    $binDir = Join-Path $bundleRoot "bin"
    Ensure-Directory -Path $binDir
    Set-Content -LiteralPath (Join-Path $bundleRoot ".csgclaw-bundle.json") -Value "{""app"":""csgclaw"",""layout"":""official-bundle"",""version"":""$($script:Version)""}" -NoNewline

    $targetEnv = @{
        CGO_ENABLED = "0"
        GOOS        = $Goos
        GOARCH      = $Goarch
    }
    Invoke-GoBuild -OutputPath (Join-Path $binDir (Get-BinaryName -BaseName "csgclaw" -Goos $Goos)) -PackagePath "./cmd/csgclaw" -Ldflags $script:Ldflags -Env $targetEnv -Tags $script:GoBuildTags -Quiet
    Invoke-GoBuild -OutputPath (Join-Path $binDir (Get-BinaryName -BaseName "csgclaw-cli" -Goos $Goos)) -PackagePath $script:HostCliCmdPath -Ldflags $script:CliLdflags -Env $targetEnv -Quiet
    Fetch-CodexCli -Goos $Goos -Goarch $Goarch -OutputDir $binDir
    Invoke-Checked -FilePath "go" -Arguments @("run", "./scripts/fetch-rclone/main.go", $Goos, $Goarch, $binDir)
    Invoke-Checked -FilePath "go" -Arguments @("run", "./scripts/fetch-cua-driver/main.go", $Goos, $Goarch, $binDir)

    if ($Goos -eq "windows") {
        Invoke-GoBuild `
            -OutputPath (Join-Path $outputRoot "csgclaw-update-helper.exe") `
            -PackagePath "./cmd/csgclaw-desktop-update-helper" `
            -Ldflags "-s -w -H=windowsgui" `
            -Env $targetEnv `
            -Quiet
        Invoke-GoBuild `
            -OutputPath (Join-Path $outputRoot "csgclaw-launcher.exe") `
            -PackagePath "./cmd/csgclaw-desktop-launcher" `
            -Ldflags "-s -w -H=windowsgui" `
            -Env $targetEnv `
            -Quiet
    }

    Write-Host "Desktop backend ready: $bundleRoot"
}

function Get-PeMachineType {
    param(
        [Parameter(Mandatory = $true)][byte[]]$Bytes,
        [Parameter(Mandatory = $true)][string]$Label
    )

    if ($Bytes.Length -lt 0x40) {
        throw "$Label is too small to be a PE executable."
    }
    if ($Bytes[0] -ne 0x4D -or $Bytes[1] -ne 0x5A) {
        throw "$Label is not a PE executable."
    }
    $peOffset = [BitConverter]::ToInt32($Bytes, 0x3C)
    if ($peOffset -lt 0 -or ($peOffset + 6) -gt $Bytes.Length -or
        $Bytes[$peOffset] -ne 0x50 -or $Bytes[$peOffset + 1] -ne 0x45 -or
        $Bytes[$peOffset + 2] -ne 0 -or $Bytes[$peOffset + 3] -ne 0) {
        throw "$Label has an invalid PE header."
    }
    return [BitConverter]::ToUInt16($Bytes, $peOffset + 4)
}

function Test-WindowsLauncherMarker {
    param([Parameter(Mandatory = $true)][byte[]]$Bytes)
    $text = [Text.Encoding]::ASCII.GetString($Bytes)
    return [regex]::IsMatch($text, 'csgclaw-windows-launcher/v[0-9]+')
}

function Assert-WindowsLauncherMetadata {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Label,
        [Parameter(Mandatory = $true)][int]$ExpectedMachine,
        [Parameter(Mandatory = $true)][string]$ExpectedMachineHex
    )

    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
        throw "$Label is missing: $Path"
    }
    $bytes = [IO.File]::ReadAllBytes($Path)
    if (-not (Test-WindowsLauncherMarker -Bytes $bytes)) {
        throw "$Label is not the custom Windows root launcher."
    }
    $machine = Get-PeMachineType -Bytes $bytes -Label $Label
    if ($machine -ne $ExpectedMachine) {
        $machineHex = "0x{0:X4}" -f $machine
        throw "$Label targets PE machine $machineHex but package architecture requires $ExpectedMachineHex."
    }
    $info = [Diagnostics.FileVersionInfo]::GetVersionInfo($Path)
    if ([string]::IsNullOrWhiteSpace($info.FileVersion) -or
        [string]::IsNullOrWhiteSpace($info.ProductName) -or
        [string]::IsNullOrWhiteSpace($info.CompanyName)) {
        throw "$Label is missing resource-stamped version metadata."
    }
    if (-not ("CsgclawWindowsIconCheck" -as [type])) {
        Add-Type -TypeDefinition 'using System; using System.Runtime.InteropServices; public static class CsgclawWindowsIconCheck { [DllImport("shell32.dll", CharSet = CharSet.Unicode)] public static extern int ExtractIconEx(string file, int index, IntPtr[] large, IntPtr[] small, int count); }'
    }
    $iconCount = [CsgclawWindowsIconCheck]::ExtractIconEx($Path, -1, $null, $null, 0)
    if ($iconCount -lt 1) {
        throw "$Label is missing its application icon resources."
    }
    return $info
}

function Assert-WindowsVersionInfoMatches {
    param(
        [Parameter(Mandatory = $true)][Diagnostics.FileVersionInfo]$Info,
        [Parameter(Mandatory = $true)][Diagnostics.FileVersionInfo]$ExpectedInfo,
        [Parameter(Mandatory = $true)][string]$Label,
        [Parameter(Mandatory = $true)][string]$ExpectedLabel
    )

    foreach ($field in @("FileVersion", "ProductName", "CompanyName", "FileDescription")) {
        if ($Info.$field -ne $ExpectedInfo.$field) {
            throw "$Label $field '$($Info.$field)' does not match $ExpectedLabel '$($ExpectedInfo.$field)'."
        }
    }
}

function Assert-WindowsExecutableSignature {
    param(
        [Parameter(Mandatory = $true)][string]$Path,
        [Parameter(Mandatory = $true)][string]$Label,
        [string]$ExpectedThumbprint = ""
    )

    $signature = Get-AuthenticodeSignature -LiteralPath $Path
    if ($null -eq $signature -or $null -eq $signature.SignerCertificate) {
        throw "$Label is missing an Authenticode signature."
    }
    if ($signature.SignatureType -ne "Authenticode") {
        throw "$Label is not Authenticode-signed (found $($signature.SignatureType))."
    }
    if ($signature.Status -notin @("Valid", "UnknownError")) {
        throw "$Label has an invalid Authenticode signature ($($signature.Status)): $($signature.StatusMessage)"
    }
    $thumbprint = $signature.SignerCertificate.Thumbprint
    if ([string]::IsNullOrWhiteSpace($thumbprint)) {
        throw "$Label signature has no signer certificate."
    }
    if (-not [string]::IsNullOrWhiteSpace($ExpectedThumbprint) -and
        $thumbprint -ne $ExpectedThumbprint) {
        throw "$Label signer certificate $thumbprint does not match release certificate $ExpectedThumbprint."
    }
    return $thumbprint
}

function Get-ZipArchiveEntry {
    param(
        [Parameter(Mandatory = $true)][IO.Compression.ZipArchive]$Archive,
        [Parameter(Mandatory = $true)][string]$FullName
    )

    $normalized = $FullName.Replace('\', '/')
    $entries = @($Archive.Entries | Where-Object { $_.FullName.Replace('\', '/') -ieq $normalized })
    if ($entries.Count -ne 1) {
        throw "Expected exactly one '$FullName' entry in the Squirrel package, found $($entries.Count)."
    }
    return $entries[0]
}

function Get-Sha256Hex {
    param([Parameter(Mandatory = $true)][string]$Path)
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash
}

function Assert-WindowsSquirrelLauncherPackage {
    param(
        [Parameter(Mandatory = $true)][string]$MakeDirectory,
        [Parameter(Mandatory = $true)][string]$DesktopArch
    )

    $expectedMachine = switch ($DesktopArch) {
        "x64" { [int]0x8664 }
        "arm64" { [int]0xAA64 }
        default { throw "Unsupported Windows desktop architecture for launcher verification: $DesktopArch" }
    }
    $expectedMachineHex = "0x{0:X4}" -f $expectedMachine

    $packageDirectory = Join-Path $MakeDirectory "squirrel.windows\$DesktopArch"
    $packages = @(
        Get-ChildItem -LiteralPath $packageDirectory -Filter "*-full.nupkg" -File -ErrorAction SilentlyContinue |
            Sort-Object LastWriteTimeUtc -Descending
    )
    if ($packages.Count -lt 1) {
        throw "Expected a Windows Squirrel full package under $packageDirectory, found none."
    }
    # Remote release sync can leave older full packages beside the new one.
    $package = $packages[0]
    $launcherPath = Join-Path $script:DesktopDir "out/input/$($script:TargetOs)-$($script:TargetArch)/csgclaw-launcher.exe"
    if (-not (Test-Path -LiteralPath $launcherPath -PathType Leaf)) {
        throw "Windows root launcher was not built: $launcherPath"
    }
    $launcherBytes = [IO.File]::ReadAllBytes($launcherPath)
    if (-not (Test-WindowsLauncherMarker -Bytes $launcherBytes)) {
        throw "Built Windows root launcher is missing its version marker."
    }
    $launcherMachine = Get-PeMachineType -Bytes $launcherBytes -Label "Built Windows root launcher"
    if ($launcherMachine -ne $expectedMachine) {
        $launcherMachineHex = "0x{0:X4}" -f $launcherMachine
        throw "Built Windows root launcher targets PE machine $launcherMachineHex but package architecture $DesktopArch requires $expectedMachineHex."
    }

    $signingConfigured = (
        (-not [string]::IsNullOrWhiteSpace($env:CSGCLAW_WINDOWS_SIGN_TOOL) -and
            -not [string]::IsNullOrWhiteSpace($env:CSGCLAW_WINDOWS_SIGN_PARAMS)) -or
        (-not [string]::IsNullOrWhiteSpace($env:CSGCLAW_WINDOWS_CERTIFICATE_FILE) -and
            -not [string]::IsNullOrWhiteSpace($env:CSGCLAW_WINDOWS_CERTIFICATE_PASSWORD))
    )

    $applicationDirectory = @(
        Get-ChildItem -LiteralPath (Join-Path $script:DesktopDir "out") -Directory -ErrorAction SilentlyContinue |
            Where-Object { $_.Name -eq "CSGClaw-win32-$DesktopArch" }
    ) | Select-Object -First 1
    if ($null -eq $applicationDirectory) {
        $applicationDirectory = @(
            Get-ChildItem -LiteralPath (Join-Path $script:DesktopDir "out") -Directory -ErrorAction SilentlyContinue |
                Where-Object { $_.Name -like "CSGClaw-win32-$DesktopArch*" }
        ) | Select-Object -First 1
    }
    if ($null -eq $applicationDirectory) {
        throw "Packaged Windows application directory was not found under $($script:DesktopDir)/out; cannot verify the bundled root launcher."
    }
    $applicationExe = Join-Path $applicationDirectory.FullName "CSGClaw.exe"
    $packagedLauncherPath = Join-Path $applicationDirectory.FullName "resources\csgclaw-launcher.exe"
    if (-not (Test-Path -LiteralPath $applicationExe -PathType Leaf)) {
        throw "Packaged Windows application executable is missing: $applicationExe"
    }
    $applicationInfo = [Diagnostics.FileVersionInfo]::GetVersionInfo($applicationExe)
    if ([string]::IsNullOrWhiteSpace($applicationInfo.FileVersion) -or
        [string]::IsNullOrWhiteSpace($applicationInfo.ProductName) -or
        [string]::IsNullOrWhiteSpace($applicationInfo.CompanyName)) {
        throw "Packaged CSGClaw.exe is missing version resources."
    }
    $packagedLauncherInfo = Assert-WindowsLauncherMetadata `
        -Path $packagedLauncherPath `
        -Label "Packaged resources\csgclaw-launcher.exe" `
        -ExpectedMachine $expectedMachine `
        -ExpectedMachineHex $expectedMachineHex
    Assert-WindowsVersionInfoMatches `
        -Info $packagedLauncherInfo `
        -ExpectedInfo $applicationInfo `
        -Label "Packaged resources\csgclaw-launcher.exe" `
        -ExpectedLabel "packaged CSGClaw.exe"

    $expectedThumbprint = ""
    if ($signingConfigured) {
        $expectedThumbprint = Assert-WindowsExecutableSignature -Path $applicationExe -Label "Packaged CSGClaw.exe"
        $packagedLauncherThumbprint = Assert-WindowsExecutableSignature `
            -Path $packagedLauncherPath `
            -Label "Packaged resources\csgclaw-launcher.exe" `
            -ExpectedThumbprint $expectedThumbprint
        $expectedThumbprint = $packagedLauncherThumbprint
    }

    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $work = Join-Path ([IO.Path]::GetTempPath()) ("csgclaw-launcher-verify-" + [guid]::NewGuid().ToString("N"))
    $null = [IO.Directory]::CreateDirectory($work)
    try {
        $stubPath = Join-Path $work "CSGClaw_ExecutionStub.exe"
        $nupkgAppPath = Join-Path $work "nupkg\CSGClaw.exe"
        $nupkgLauncherPath = Join-Path $work "nupkg\resources\csgclaw-launcher.exe"
        $null = [IO.Directory]::CreateDirectory((Split-Path -Parent $nupkgAppPath))
        $null = [IO.Directory]::CreateDirectory((Split-Path -Parent $nupkgLauncherPath))
        $archive = [IO.Compression.ZipFile]::OpenRead($package.FullName)
        try {
            $stubEntry = @($archive.Entries | Where-Object { $_.Name -ieq "CSGClaw_ExecutionStub.exe" }) | Select-Object -First 1
            if ($null -eq $stubEntry) {
                throw "Windows Squirrel package is missing CSGClaw_ExecutionStub.exe: $($package.FullName)"
            }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($stubEntry, $stubPath, $true)
            $appEntry = Get-ZipArchiveEntry -Archive $archive -FullName "lib/net45/CSGClaw.exe"
            [IO.Compression.ZipFileExtensions]::ExtractToFile($appEntry, $nupkgAppPath, $true)
            $bundledEntry = Get-ZipArchiveEntry -Archive $archive -FullName "lib/net45/resources/csgclaw-launcher.exe"
            [IO.Compression.ZipFileExtensions]::ExtractToFile($bundledEntry, $nupkgLauncherPath, $true)
        }
        finally {
            $archive.Dispose()
        }

        # Squirrel can re-sign the packaged resources\csgclaw-launcher.exe with
        # its own signer, so compare properties below instead of raw bytes.
        $nupkgAppInfo = [Diagnostics.FileVersionInfo]::GetVersionInfo($nupkgAppPath)
        Assert-WindowsVersionInfoMatches `
            -Info $nupkgAppInfo `
            -ExpectedInfo $applicationInfo `
            -Label "Packaged nupkg CSGClaw.exe" `
            -ExpectedLabel "packaged CSGClaw.exe"

        $stubInfo = Assert-WindowsLauncherMetadata `
            -Path $stubPath `
            -Label "CSGClaw_ExecutionStub.exe" `
            -ExpectedMachine $expectedMachine `
            -ExpectedMachineHex $expectedMachineHex
        Assert-WindowsVersionInfoMatches `
            -Info $stubInfo `
            -ExpectedInfo $applicationInfo `
            -Label "CSGClaw_ExecutionStub.exe" `
            -ExpectedLabel "packaged CSGClaw.exe"

        $bundledInfo = Assert-WindowsLauncherMetadata `
            -Path $nupkgLauncherPath `
            -Label "nupkg resources\csgclaw-launcher.exe" `
            -ExpectedMachine $expectedMachine `
            -ExpectedMachineHex $expectedMachineHex
        Assert-WindowsVersionInfoMatches `
            -Info $bundledInfo `
            -ExpectedInfo $applicationInfo `
            -Label "nupkg resources\csgclaw-launcher.exe" `
            -ExpectedLabel "packaged CSGClaw.exe"

        if ($signingConfigured) {
            $null = Assert-WindowsExecutableSignature `
                -Path $stubPath `
                -Label "CSGClaw_ExecutionStub.exe" `
                -ExpectedThumbprint $expectedThumbprint
            $null = Assert-WindowsExecutableSignature `
                -Path $nupkgLauncherPath `
                -Label "nupkg resources\csgclaw-launcher.exe" `
                -ExpectedThumbprint $expectedThumbprint
        }

        $hostDesktopArch = switch ($script:HostGoarch) {
            "amd64" { "x64" }
            "arm64" { "arm64" }
            default { $script:HostGoarch }
        }
        if ($DesktopArch -ne $hostDesktopArch) {
            Write-Host "Skipping launcher runtime check for cross-architecture package ($DesktopArch on $hostDesktopArch)."
        }
        else {
            $stdout = Join-Path $work "launcher.stdout"
            $stderr = Join-Path $work "launcher.stderr"
            $process = Start-Process -FilePath $stubPath -ArgumentList @("--csgclaw-launcher-version") -PassThru -Wait -RedirectStandardOutput $stdout -RedirectStandardError $stderr
            if ($process.ExitCode -ne 0) {
                throw "CSGClaw_ExecutionStub.exe --csgclaw-launcher-version exited with $($process.ExitCode)."
            }
            $launcherOutput = ""
            if (Test-Path -LiteralPath $stdout) {
                $rawOutput = Get-Content -LiteralPath $stdout -Raw -ErrorAction SilentlyContinue
                if ($null -ne $rawOutput) {
                    $launcherOutput = [string]$rawOutput
                }
            }
            if (-not [regex]::IsMatch($launcherOutput, 'csgclaw-windows-launcher/v[0-9]+')) {
                throw "CSGClaw_ExecutionStub.exe did not run the custom Windows root launcher entrypoint."
            }
        }

        # Simulate self-heal with the real runtime helper against the nupkg
        # launcher: the repaired root must have the same stamped metadata and
        # signature as the packaged launcher, not raw Go bytes.
        $repairRoot = Join-Path $work "repair"
        $repairedPath = Join-Path $repairRoot "CSGClaw.exe"
        $repairVersionDir = Join-Path $repairRoot "app-0.0.0"
        $repairResourcesDir = Join-Path $repairVersionDir "resources"
        $null = [IO.Directory]::CreateDirectory($repairResourcesDir)
        [IO.File]::WriteAllText((Join-Path $repairVersionDir "CSGClaw.exe"), "versioned")
        [IO.File]::WriteAllText((Join-Path $repairResourcesDir "app.asar"), "asar")
        [IO.File]::WriteAllText((Join-Path $repairRoot "Update.exe"), "update")
        $legacyStubPath = Join-Path $script:DesktopDir "node_modules\electron-winstaller\vendor\StubExecutable.exe"
        if (-not (Test-Path -LiteralPath $legacyStubPath -PathType Leaf)) {
            throw "Vendor Squirrel StubExecutable.exe is missing: $legacyStubPath"
        }
        Copy-Item -LiteralPath $legacyStubPath -Destination (Join-Path $repairRoot "CSGClaw.exe")
        Copy-Item -LiteralPath $nupkgLauncherPath -Destination (Join-Path $repairResourcesDir "csgclaw-launcher.exe")
        $repairScriptPath = Join-Path $work "verify-repair.cjs"
        $repairScript = @'
const { ensureWindowsRootLauncher } = require(process.argv[2]);
const result = ensureWindowsRootLauncher({
  platform: "win32",
  windowsStore: false,
  packaged: true,
  executablePath: process.argv[3],
  resourcesPath: process.argv[4],
  argv: ["CSGClaw.exe"],
});
if (result !== "repaired") {
  console.error("unexpected root launcher repair result: " + result);
  process.exit(1);
}
'@
        [IO.File]::WriteAllText($repairScriptPath, $repairScript)
        $node = Get-CommandPathOrNull "node"
        if ($null -eq $node) {
            throw "missing required command: node"
        }
        $runtimeModule = Join-Path $script:DesktopDir "dist\main\squirrelRootLauncher.js"
        if (-not (Test-Path -LiteralPath $runtimeModule -PathType Leaf)) {
            throw "Compiled Windows root launcher runtime helper is missing: $runtimeModule"
        }
        & $node $repairScriptPath $runtimeModule (Join-Path $repairVersionDir "CSGClaw.exe") $repairResourcesDir
        if ($LASTEXITCODE -ne 0) {
            throw "Windows root launcher self-heal simulation failed on the packaged launcher."
        }
        if ((Get-Sha256Hex -Path $repairedPath) -ne (Get-Sha256Hex -Path $nupkgLauncherPath)) {
            throw "Repaired root launcher differs from resources\csgclaw-launcher.exe."
        }
        $repairedInfo = Assert-WindowsLauncherMetadata `
            -Path $repairedPath `
            -Label "Repaired root CSGClaw.exe" `
            -ExpectedMachine $expectedMachine `
            -ExpectedMachineHex $expectedMachineHex
        Assert-WindowsVersionInfoMatches `
            -Info $repairedInfo `
            -ExpectedInfo $applicationInfo `
            -Label "Repaired root CSGClaw.exe" `
            -ExpectedLabel "packaged CSGClaw.exe"
        if ($signingConfigured) {
            $null = Assert-WindowsExecutableSignature `
                -Path $repairedPath `
                -Label "Repaired root CSGClaw.exe" `
                -ExpectedThumbprint $expectedThumbprint
        }
    }
    finally {
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
    }
    Write-Host "Verified Windows root launcher inside $($package.Name), including self-heal source and repaired root metadata/signature."
}

function Resolve-CodexCliDownloadTarget {
    param(
        [Parameter(Mandatory = $true)][string]$Goos,
        [Parameter(Mandatory = $true)][string]$Goarch
    )

    if (-not (Test-Path -LiteralPath $script:CodexCliPlatformsPath -PathType Leaf)) {
        throw "Codex CLI platform map is missing: $script:CodexCliPlatformsPath"
    }

    foreach ($rawLine in Get-Content -LiteralPath $script:CodexCliPlatformsPath) {
        $line = $rawLine.Trim()
        if ([string]::IsNullOrWhiteSpace($line) -or $line.StartsWith("#")) {
            continue
        }
        $fields = $line -split "\s+"
        if ($fields.Count -ne 4) {
            throw "invalid Codex CLI platform map entry: $rawLine"
        }
        if ($fields[0] -eq $Goos -and $fields[1] -eq $Goarch) {
            return @{ Target = $fields[2]; Binary = $fields[3] }
        }
    }

    throw "unsupported bundled Codex CLI target: $Goos/$Goarch"
}

function Invoke-CodexCliDownload {
    param(
        [Parameter(Mandatory = $true)][string]$Uri,
        [Parameter(Mandatory = $true)][string]$OutputPath,
        [int]$MaxAttempts = 3,
        [int]$TimeoutSec = 120
    )

    $partialPath = "$OutputPath.download"
    $previousProgressPreference = $ProgressPreference
    try {
        # Windows PowerShell renders Invoke-WebRequest progress updates slowly
        # for large release binaries. Keep the setting local to this download.
        $ProgressPreference = "SilentlyContinue"

        for ($attempt = 1; $attempt -le $MaxAttempts; $attempt++) {
            if (Test-Path -LiteralPath $partialPath) {
                Remove-Item -LiteralPath $partialPath -Force
            }
            try {
                Invoke-WebRequest -Uri $Uri -OutFile $partialPath -UseBasicParsing -TimeoutSec $TimeoutSec -ErrorAction Stop
                if (-not (Test-Path -LiteralPath $partialPath -PathType Leaf) -or (Get-Item -LiteralPath $partialPath).Length -eq 0) {
                    throw "downloaded Codex CLI file is empty"
                }
                Move-Item -LiteralPath $partialPath -Destination $OutputPath -Force
                return
            }
            catch {
                if ($attempt -eq $MaxAttempts) {
                    throw "download bundled Codex CLI after $MaxAttempts attempts: $($_.Exception.Message)"
                }
                Write-Warning "Codex CLI download attempt $attempt of $MaxAttempts failed: $($_.Exception.Message); retrying"
                Start-Sleep -Seconds (2 * $attempt)
            }
        }
    }
    finally {
        $ProgressPreference = $previousProgressPreference
        if (Test-Path -LiteralPath $partialPath) {
            Remove-Item -LiteralPath $partialPath -Force
        }
    }
}

function Assert-CodexCliChecksum {
    param([string]$Path, [string]$Expected)

    $algorithm = [System.Security.Cryptography.SHA256]::Create()
    try {
        $stream = [System.IO.File]::OpenRead($Path)
        try {
            $actual = [BitConverter]::ToString($algorithm.ComputeHash($stream)).Replace("-", "").ToLowerInvariant()
        }
        finally {
            $stream.Dispose()
        }
    }
    finally {
        $algorithm.Dispose()
    }
    if ($actual -ne $Expected) {
        throw "Codex CLI checksum mismatch: $(Split-Path -Leaf $Path)"
    }
}

function Fetch-CodexCli {
    param(
        [Parameter(Mandatory = $true)][string]$Goos,
        [Parameter(Mandatory = $true)][string]$Goarch,
        [Parameter(Mandatory = $true)][string]$OutputDir
    )

    $target = Resolve-CodexCliDownloadTarget -Goos $Goos -Goarch $Goarch
    $version = (Get-Content -LiteralPath (Join-Path $RootDir "scripts/codex-cli-version.txt") -Raw).Trim()
    if ($version -notmatch '^\d+\.\d+\.\d+$') {
        throw "invalid bundled Codex CLI version: $version"
    }
    $artifact = "codex-package-$($target.Target).tar.gz"
    $checksums = @(Get-Content -LiteralPath (Join-Path $RootDir "scripts/codex-cli-checksums.txt") | ForEach-Object {
        $fields = $_.Trim() -split '\s+'
        if ($fields.Count -eq 2 -and $fields[1] -eq $artifact) { $fields[0] }
    })
    if ($checksums.Count -ne 1 -or $checksums[0] -notmatch '^[0-9a-f]{64}$') {
        throw "missing or invalid Codex CLI checksum: $artifact"
    }
    $mirrorArtifact = "codex-package_$($version)_$($Goos)_$($Goarch).tar.gz"
    $mirrorUrl = "$($script:CodexCliDownloadBaseUrl.TrimEnd('/'))/v$version/$mirrorArtifact"
    $officialDownloadUrl = "$($script:CodexCliOfficialDownloadBaseUrl.TrimEnd('/'))/rust-v$version/$artifact"
    $tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("csgclaw-codex-" + [guid]::NewGuid().ToString("N"))
    Ensure-Directory -Path $tmpDir
    Ensure-Directory -Path $OutputDir

    try {
        Write-Host "fetching bundled Codex CLI $mirrorUrl"
        $archivePath = Join-Path $tmpDir "codex.tar.gz"
        $extractDir = Join-Path $tmpDir "extract"
        Ensure-Directory -Path $extractDir
        try {
            Invoke-CodexCliDownload -Uri $mirrorUrl -OutputPath $archivePath -MaxAttempts 1 -TimeoutSec 5
        }
        catch {
            Write-Warning "Codex CLI mirror failed or timed out; falling back to $officialDownloadUrl"
            Invoke-CodexCliDownload -Uri $officialDownloadUrl -OutputPath $archivePath
        }
        Assert-CodexCliChecksum -Path $archivePath -Expected $checksums[0]
        $tar = Get-CommandPathOrNull "tar"
        if ($null -eq $tar) {
            throw "missing required command: tar"
        }
        Invoke-Checked -FilePath $tar -Arguments @("-xzf", $archivePath, "-C", $extractDir)
        $binaryPath = Join-Path (Join-Path $extractDir "bin") $target.Binary
        if (-not (Test-Path -LiteralPath $binaryPath -PathType Leaf)) {
            throw "Codex archive did not contain expected binary: $($target.Binary)"
        }
        foreach ($entry in @("codex-package.json", "codex-resources", "codex-path")) {
            if (-not (Test-Path -LiteralPath (Join-Path $extractDir $entry))) {
                throw "Codex package did not contain expected entry: $entry"
            }
        }
        $packageRoot = Split-Path -Parent ([System.IO.Path]::GetFullPath($OutputDir))
        foreach ($entry in @("codex-resources", "codex-path")) {
            $destination = Join-Path $packageRoot $entry
            if (Test-Path -LiteralPath $destination) {
                Remove-Item -LiteralPath $destination -Recurse -Force
            }
            Copy-Item -LiteralPath (Join-Path $extractDir $entry) -Destination $destination -Recurse -Force
        }
        Copy-Item -LiteralPath (Join-Path $extractDir "codex-package.json") -Destination $packageRoot -Force
        Get-ChildItem -LiteralPath (Join-Path $extractDir "bin") | Copy-Item -Destination $OutputDir -Recurse -Force
    }
    finally {
        if (Test-Path -LiteralPath $tmpDir) {
            Remove-Item -LiteralPath $tmpDir -Recurse -Force
        }
    }
}

function Require-WebAssets {
    param([Parameter(Mandatory = $true)][string]$AppName)

    if ($AppName -ne "csgclaw") {
        return
    }

    $indexPath = Join-Path $script:WebStaticDistDir "index.html"
    if (Test-Path -LiteralPath $indexPath -PathType Leaf) {
        return
    }

    throw "missing Web UI build output: $indexPath.`nBuild the embedded Web UI assets before packaging $AppName."
}

function Invoke-PackageRelease {
    param(
        [Parameter(Mandatory = $true)][string]$AppName,
        [Parameter(Mandatory = $true)][string]$Goos,
        [Parameter(Mandatory = $true)][string]$Goarch
    )

    Require-WebAssets -AppName $AppName
    Ensure-Directory -Path $script:DistDir

    $tmpDir = Join-Path ([System.IO.Path]::GetTempPath()) ("csgclaw-package-" + [guid]::NewGuid().ToString("N"))
    Ensure-Directory -Path $tmpDir

    try {
        $binaryName = Get-BinaryName -BaseName $AppName -Goos $Goos
        $binaryOutput = Join-Path $tmpDir $binaryName
        $archiveSourcePath = $binaryOutput
        $archiveInput = $binaryName

        if ($AppName -eq "csgclaw") {
            $bundleRoot = Join-Path $tmpDir $AppName
            $stageDir = Join-Path $bundleRoot "bin"
            Ensure-Directory -Path $stageDir
            $binaryOutput = Join-Path $stageDir $binaryName
            $archiveSourcePath = $bundleRoot
            $archiveInput = $AppName
            Set-Content -LiteralPath (Join-Path $bundleRoot ".csgclaw-bundle.json") -Value "{""app"":""csgclaw"",""layout"":""official-bundle"",""version"":""$($script:Version)""}" -NoNewline
        }

        $packagePath = if ($AppName -eq "csgclaw-cli") { "./cmd/csgclaw-cli" } else { "./cmd/csgclaw" }
        $ldflags = if ($AppName -eq "csgclaw-cli") { $script:CliLdflags } else { $script:Ldflags }
        $env = @{
            GOOS   = $Goos
            GOARCH = $Goarch
        }
        if (-not [string]::IsNullOrWhiteSpace($script:CgoEnabled)) {
            $env["CGO_ENABLED"] = $script:CgoEnabled
        }

        Invoke-GoBuild -OutputPath $binaryOutput -PackagePath $packagePath -Ldflags $ldflags -Env $env -Tags $script:GoBuildTags

        if ($AppName -eq "csgclaw") {
            $stageDir = Split-Path -Parent $binaryOutput
            Invoke-GoBuild -OutputPath (Join-Path $stageDir (Get-BinaryName -BaseName "csgclaw-cli" -Goos $Goos)) -PackagePath $script:HostCliCmdPath -Ldflags $script:CliLdflags -Env @{
                CGO_ENABLED = "0"
                GOOS        = $Goos
                GOARCH      = $Goarch
            }
        }


        if ($AppName -eq "csgclaw") {
            Fetch-CodexCli -Goos $Goos -Goarch $Goarch -OutputDir (Split-Path -Parent $binaryOutput)
            Invoke-Checked -FilePath "go" -Arguments @("run", "./scripts/fetch-rclone/main.go", $Goos, $Goarch, (Split-Path -Parent $binaryOutput))
            Invoke-Checked -FilePath "go" -Arguments @("run", "./scripts/fetch-cua-driver/main.go", $Goos, $Goarch, (Split-Path -Parent $binaryOutput))
        }

        $archiveBase = "${AppName}_$($script:Version)_${Goos}_${Goarch}"
        if ($Goos -eq "windows") {
            $archivePath = Join-Path $script:DistDir "$archiveBase.zip"
            if (Test-Path -LiteralPath $archivePath) {
                Remove-Item -LiteralPath $archivePath -Force
            }
            Compress-Archive -LiteralPath $archiveSourcePath -DestinationPath $archivePath -Force
            Write-Host "packaged $archivePath"
            return
        }

        $tar = Get-CommandPathOrNull "tar"
        if ($null -eq $tar) {
            throw "missing required command: tar"
        }

        $archivePath = Join-Path $script:DistDir "$archiveBase.tar.gz"
        if (Test-Path -LiteralPath $archivePath) {
            Remove-Item -LiteralPath $archivePath -Force
        }

        Push-Location $tmpDir
        try {
            Invoke-Checked -FilePath $tar -Arguments @("-czf", $archivePath, $archiveInput)
        }
        finally {
            Pop-Location
        }

        Write-Host "packaged $archivePath"
    }
    finally {
        if (Test-Path -LiteralPath $tmpDir) {
            Remove-Item -LiteralPath $tmpDir -Recurse -Force
        }
    }
}

function Invoke-TargetBuild {
    Write-Host "Starting full build: Web UI, companion host binaries."
    Invoke-TargetBuildWeb
    Invoke-TargetBuildServerBin
    Write-Host "Build complete."
}

function Invoke-TargetDesktopPackage {
    param(
        [string]$WindowsChannel = ""
    )

    if ($script:TargetOs -ne "windows") {
        throw "Windows desktop packaging must run with TARGET_OS=windows."
    }

    $desktopArch = switch ($script:TargetArch) {
        "amd64" { "x64" }
        "arm64" { "arm64" }
        default { throw "unsupported Windows desktop architecture: $($script:TargetArch)" }
    }

    Ensure-DesktopDeps
    Invoke-TargetBuildWeb -Summary
    Write-Host "Building desktop backend ($($script:TargetOs)/$($script:TargetArch))..."
    Invoke-DesktopBackendBundle -Goos $script:TargetOs -Goarch $script:TargetArch
    Write-Host "Building desktop packages (win32/$desktopArch)..."
    if (Test-Path -LiteralPath $script:DesktopMakeDir) {
        Remove-Item -LiteralPath $script:DesktopMakeDir -Recurse -Force
    }
    $packageEnvironment = @{
        CSGCLAW_DESKTOP_GOOS    = $script:TargetOs
        CSGCLAW_DESKTOP_GOARCH  = $script:TargetArch
        CSGCLAW_DESKTOP_ARCH    = $desktopArch
        CSGCLAW_DESKTOP_VERSION = $script:Version
    }
    if (-not [string]::IsNullOrWhiteSpace($WindowsChannel)) {
        $packageEnvironment["CSGCLAW_DESKTOP_WINDOWS_CHANNEL"] = $WindowsChannel
    }
    Invoke-Pnpm -WorkingDirectory $script:DesktopDir -Arguments @("--silent", "make", "--platform=win32", "--arch=$desktopArch") -Env $packageEnvironment
    if ($WindowsChannel -ne "store") {
        Assert-WindowsSquirrelLauncherPackage -MakeDirectory $script:DesktopMakeDir -DesktopArch $desktopArch
    }

    $packages = @(
        Get-ChildItem -LiteralPath $script:DesktopMakeDir -Recurse -File -ErrorAction SilentlyContinue |
            Where-Object {
                $_.Length -gt 0 -and
                ($_.Name -like "*-Setup.exe" -or $_.Extension -eq ".msix")
            }
    )
    if ($packages.Count -eq 0) {
        throw "Electron Forge completed without producing a Windows Setup.exe or MSIX package under $script:DesktopMakeDir."
    }

    Write-Host "Desktop packages ready:"
    $packages | ForEach-Object { Write-Host "  $($_.FullName)" }
}

function Invoke-TargetRun {
    Invoke-TargetBuild
    $serverBinary = Join-Path $script:BinDir (Get-BinaryName -BaseName "csgclaw" -Goos $script:TargetOs)
    Invoke-Checked -FilePath $serverBinary -Arguments @("serve") -Env @{ Path = "$script:BinDir;$env:Path" }
}

function Invoke-TargetClean {
    $packageRoot = Split-Path -Parent ([System.IO.Path]::GetFullPath($script:BinDir))
    foreach ($path in @($script:BinDir, $script:DistDir,
        (Join-Path $packageRoot "codex-resources"), (Join-Path $packageRoot "codex-path"), (Join-Path $packageRoot "codex-package.json"))) {
        if (Test-Path -LiteralPath $path) {
            Remove-Item -LiteralPath $path -Recurse -Force
        }
    }
}

function Invoke-TargetPackage {
    Invoke-TargetBuildWeb
    Invoke-PackageRelease -AppName $script:App -Goos $script:HostGoos -Goarch $script:HostGoarch
}

function Invoke-TargetPackageAll {
    Invoke-TargetBuild
    Invoke-PackageRelease -AppName "csgclaw" -Goos $script:HostGoos -Goarch $script:HostGoarch
    Invoke-PackageRelease -AppName "csgclaw-cli" -Goos $script:HostGoos -Goarch $script:HostGoarch
}

function Invoke-TargetRelease {
    Invoke-TargetBuildWeb
    foreach ($spec in @(
            @{ App = "csgclaw"; Goos = "darwin"; Goarch = "arm64" }
            @{ App = "csgclaw-cli"; Goos = "darwin"; Goarch = "arm64" }
            @{ App = "csgclaw"; Goos = "darwin"; Goarch = "amd64" }
            @{ App = "csgclaw-cli"; Goos = "darwin"; Goarch = "amd64" }
            @{ App = "csgclaw"; Goos = "linux"; Goarch = "amd64" }
            @{ App = "csgclaw-cli"; Goos = "linux"; Goarch = "amd64" }
            @{ App = "csgclaw"; Goos = "linux"; Goarch = "arm64" }
            @{ App = "csgclaw-cli"; Goos = "linux"; Goarch = "arm64" }
            @{ App = "csgclaw"; Goos = "windows"; Goarch = "amd64" }
            @{ App = "csgclaw-cli"; Goos = "windows"; Goarch = "amd64" }
        )) {
        Invoke-PackageRelease -AppName $spec.App -Goos $spec.Goos -Goarch $spec.Goarch
    }
}

$script:App = Get-EnvOrDefault -Name "APP" -Default "csgclaw"
$script:BinDir = Get-EnvOrDefault -Name "BIN_DIR" -Default (Join-Path $RootDir "bin")
$script:DistDir = Get-EnvOrDefault -Name "DIST_DIR" -Default (Join-Path $RootDir "dist")
$script:VersionPkg = Get-EnvOrDefault -Name "VERSION_PKG" -Default "csgclaw/internal/version"
$script:Version = Get-EnvOrDefault -Name "VERSION" -Default (Resolve-Version)
$script:Commit = Get-EnvOrDefault -Name "COMMIT" -Default (Resolve-Commit)
$script:BuildTime = Get-EnvOrDefault -Name "BUILD_TIME" -Default ((Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ"))
$script:Ldflags = Get-EnvOrDefault -Name "LDFLAGS" -Default "-X $($script:VersionPkg).Version=$($script:Version) -X $($script:VersionPkg).Commit=$($script:Commit) -X $($script:VersionPkg).BuildTime=$($script:BuildTime)"
$script:CliLdflags = Get-EnvOrDefault -Name "CLI_LDFLAGS" -Default "-s -w $($script:Ldflags)"
$script:CgoEnabled = Get-EnvOrDefault -Name "CGO_ENABLED" -Default "0"
$script:WebAppDir = Get-EnvOrDefault -Name "WEB_APP_DIR" -Default (Join-Path $RootDir "web/packages/app")
$script:WebStaticDistDir = Get-EnvOrDefault -Name "WEB_STATIC_DIST_DIR" -Default (Join-Path $RootDir "web/static-dist")
$script:DesktopDir = Get-EnvOrDefault -Name "DESKTOP_DIR" -Default (Join-Path $RootDir "desktop")
$script:DesktopMakeDir = Join-Path $script:DesktopDir "out/make"
$script:HostGoos = Resolve-GoEnv -Name "GOOS"
$script:HostGoarch = Resolve-GoEnv -Name "GOARCH"
$script:TargetOs = Get-EnvOrDefault -Name "TARGET_OS" -Default $script:HostGoos
$script:TargetArch = Get-EnvOrDefault -Name "TARGET_ARCH" -Default $script:HostGoarch
$script:GoBuildTags = Get-EnvOrDefault -Name "GO_BUILD_TAGS" -Default ""
$script:CodexCliDownloadBaseUrl = Get-EnvOrDefault -Name "CODEX_CLI_DOWNLOAD_BASE_URL" -Default "https://csgclaw.opencsg.com/codex-cli"
$script:CodexCliOfficialDownloadBaseUrl = Get-EnvOrDefault -Name "CODEX_CLI_OFFICIAL_DOWNLOAD_BASE_URL" -Default "https://github.com/openai/codex/releases/download"
$script:CodexCliPlatformsPath = Join-Path $RootDir "scripts/codex-cli-platforms.txt"
$script:HostCliCmdPath = Get-EnvOrDefault -Name "HOST_CLI_CMD_PATH" -Default "./cmd/csgclaw-cli"

Push-Location $RootDir
try {
    switch ($Target) {
        "help" { Invoke-TargetHelp }
        "fmt" { Invoke-TargetFmt }
        "test" { Invoke-TargetTest }
        "check-web-toolchain" { Invoke-TargetCheckWebToolchain }
        "check-web-layout" { Ensure-WebLayout }
        "web-install" { Invoke-TargetWebInstall }
        "web-dev" { Invoke-TargetWebDev }
        "build-web" { Invoke-TargetBuildWeb }
        "build-server-bin" { Invoke-TargetBuildServerBin }
        "build" { Invoke-TargetBuild }
        "build-all" { Invoke-TargetBuild }
        "desktop-package" { Invoke-TargetDesktopPackage }
        "desktop-msix" { Invoke-TargetDesktopPackage -WindowsChannel "store" }
        "run" { Invoke-TargetRun }
        "package" { Invoke-TargetPackage }
        "package-all" { Invoke-TargetPackageAll }
        "release" { Invoke-TargetRelease }
        "clean" { Invoke-TargetClean }
        default { throw "unknown target: $Target" }
    }
}
finally {
    Pop-Location
}
