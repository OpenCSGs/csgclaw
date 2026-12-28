Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

# Load only the checksum helper, without starting a complete product build.
$tokens = $null
$parseErrors = $null
$ast = [System.Management.Automation.Language.Parser]::ParseFile(
    (Join-Path $PSScriptRoot "build.ps1"), [ref]$tokens, [ref]$parseErrors)
if ($parseErrors.Count -ne 0) { throw "build.ps1 did not parse" }
$helper = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
        $node.Name -eq "Assert-CodexCliChecksum"
}, $true)
if ($null -eq $helper) { throw "Checksum helper was not found" }
$peHelper = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
        $node.Name -eq "Get-PeMachineType"
}, $true)
if ($null -eq $peHelper) { throw "PE machine helper was not found" }
$launcherMarkerHelper = $ast.Find({ param($node)
    $node -is [System.Management.Automation.Language.FunctionDefinitionAst] -and
        $node.Name -eq "Test-WindowsLauncherMarker"
}, $true)
if ($null -eq $launcherMarkerHelper) { throw "Windows launcher marker helper was not found" }
Invoke-Expression $helper.Extent.Text
Invoke-Expression $peHelper.Extent.Text
Invoke-Expression $launcherMarkerHelper.Extent.Text

$validMarker = [Text.Encoding]::ASCII.GetBytes("MZ csgclaw-windows-launcher/v1 payload")
$newerMarker = [Text.Encoding]::ASCII.GetBytes("MZ csgclaw-windows-launcher/v12 payload")
$invalidMarker = [Text.Encoding]::ASCII.GetBytes("MZ csgclaw-windows-launcher/vx payload")
$barePrefix = [Text.Encoding]::ASCII.GetBytes("MZ csgclaw-windows-launcher/v payload")
if (-not (Test-WindowsLauncherMarker -Bytes $validMarker)) { throw "Valid v1 launcher marker was rejected" }
if (-not (Test-WindowsLauncherMarker -Bytes $newerMarker)) { throw "Valid v12 launcher marker was rejected" }
if (Test-WindowsLauncherMarker -Bytes $invalidMarker) { throw "Non-numeric launcher marker was accepted" }
if (Test-WindowsLauncherMarker -Bytes $barePrefix) { throw "Bare launcher marker prefix was accepted" }

# Validate PE machine parsing against a minimal PE header fixture.
$pe = New-Object byte[] 0x100
$pe[0] = 0x4D
$pe[1] = 0x5A
[BitConverter]::GetBytes([int]0x80).CopyTo($pe, 0x3C)
$pe[0x80] = 0x50
$pe[0x81] = 0x45
[BitConverter]::GetBytes([uint16]0x8664).CopyTo($pe, 0x84)
if ((Get-PeMachineType -Bytes $pe -Label "pe fixture") -ne 0x8664) {
    throw "PE machine helper did not read the x64 machine type"
}
$invalidPe = $pe.Clone()
$invalidPe[0] = 0
$rejectedPe = $false
try {
    Get-PeMachineType -Bytes $invalidPe -Label "invalid pe fixture"
}
catch {
    if ($_.Exception.Message -notlike "invalid pe fixture*") { throw }
    $rejectedPe = $true
}
if (-not $rejectedPe) { throw "Invalid PE fixture was accepted" }

# Reproduce the missing command from the Windows release environment.
function Get-FileHash { throw "Get-FileHash is unavailable in this test" }
$directory = Join-Path ([IO.Path]::GetTempPath()) ("csgclaw-checksum-" + [guid]::NewGuid().ToString("N"))
$null = [IO.Directory]::CreateDirectory($directory)
$path = Join-Path $directory "codex[package].tar.gz"
try {
    [IO.File]::WriteAllBytes($path, [Text.Encoding]::ASCII.GetBytes("abc"))
    Assert-CodexCliChecksum -Path $path -Expected "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
    $rejected = $false
    try {
        Assert-CodexCliChecksum -Path $path -Expected ("0" * 64)
    }
    catch {
        if ($_.Exception.Message -notlike "Codex CLI checksum mismatch:*") { throw }
        $rejected = $true
    }
    if (-not $rejected) { throw "Incorrect checksum was accepted" }
    # A verification failure must also close the input file on Windows.
    $exclusive = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::ReadWrite, [IO.FileShare]::None)
    $exclusive.Dispose()
    Write-Host "Codex checksum verification accepts valid files, rejects corruption, and closes its stream without Get-FileHash."
}
finally {
    [IO.Directory]::Delete($directory, $true)
}
