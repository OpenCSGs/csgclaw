<#
Runs `go test` with the user's home redirected to a throwaway directory.

Why: on Windows, Go's os.UserHomeDir() reads %USERPROFILE%, not %HOME%. Tests
that call t.Setenv("HOME", t.TempDir()) therefore stay pointed at the real
profile and can write ~\.csgclaw\state.json — which is how a test fixture
("test-current-login-token", base_url 127.0.0.1:56573) replaced a real CSGHub
login and made every agent model call fail with 502.

This wrapper sets USERPROFILE/HOME for the test process only, and keeps
GOPATH/GOCACHE/GOMODCACHE on the real paths so nothing is re-downloaded.

Usage:
  .\tools\go_test_safe.ps1 -Packages ./internal/agentengine/lifecycle/
  .\tools\go_test_safe.ps1 -Packages ./internal/agentengine/... -Run TestFoo
#>
param(
    [string[]]$Packages = @('./internal/...'),
    [string]$Root = 'C:\Users\陈懒人\Desktop\csgclaw',
    [string]$Run = '',
    [switch]$Verbose
)

$ErrorActionPreference = 'Stop'
$realProfile = $env:USERPROFILE
$realGopath = 'C:\Users\陈懒人\go'
$realGocache = 'C:\Users\陈懒人\AppData\Local\go-build'
$realModcache = 'C:\Users\陈懒人\go\pkg\mod'

$fakeHome = Join-Path $env:TEMP ('csg-testhome-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Force -Path $fakeHome | Out-Null

$statePath = Join-Path $realProfile '.csgclaw\state.json'

# state.json is the app's live store (agents, participants, heartbeats keep
# changing), so a whole-file hash is useless as a leak signal. Watch only the
# auth block, which tests must never touch.
function Get-AuthFingerprint([string]$path) {
    if (-not (Test-Path $path)) { return 'absent' }
    try {
        $j = Get-Content -LiteralPath $path -Raw -Encoding UTF8 | ConvertFrom-Json
        $a = $j.auth.opencsg
        if (-not $a) { return 'no-auth' }
        return '{0}|{1}|{2}' -f $a.tokens.access_token, $a.account.base_url, $a.account.user_id
    } catch { return 'unreadable' }
}

$before = Get-AuthFingerprint $statePath

$env:USERPROFILE = $fakeHome
$env:HOME = $fakeHome
$env:GOPATH = $realGopath
$env:GOCACHE = $realGocache
$env:GOMODCACHE = $realModcache
$env:GOFLAGS = '-mod=mod'

Push-Location $Root
try {
    $goArgs = @('test', '-count=1')
    if ($Run) { $goArgs += @('-run', $Run) }
    if ($Verbose) { $goArgs += '-v' }
    $goArgs += $Packages
    & go @goArgs
    $code = $LASTEXITCODE
}
finally {
    Pop-Location
    $env:USERPROFILE = $realProfile
    $env:HOME = $realProfile
    Remove-Item -Recurse -Force $fakeHome -ErrorAction SilentlyContinue
}

$after = Get-AuthFingerprint $statePath
if ($after -match '^test-|^runner-token|127\.0\.0\.1') {
    Write-Warning "Tests wrote a FIXTURE login into the real ~/.csgclaw/state.json: $after"
    exit 3
}
if ($before -ne $after) {
    Write-Warning "Real auth block changed during the test run (a login can do this; a fixture cannot). before=$before after=$after"
}
exit $code