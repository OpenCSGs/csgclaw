$ErrorActionPreference = "Stop"
$script = Join-Path $PSScriptRoot "csgclaw_cli.py"
$candidates = @(
    @{ Exe = "py"; Prefix = @("-3") },
    @{ Exe = "python"; Prefix = @() },
    @{ Exe = "python3"; Prefix = @() }
)
foreach ($candidate in $candidates) {
    $cmd = Get-Command $candidate.Exe -ErrorAction SilentlyContinue
    if ($cmd) {
        & $cmd.Source @($candidate.Prefix + $script + $args)
        exit $LASTEXITCODE
    }
}
Write-Error "Python 3 not found. Install Python 3, or call csgclaw-cli directly."
exit 9009
