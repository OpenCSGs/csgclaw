$ErrorActionPreference = 'Stop'
$msi = Join-Path $PSScriptRoot 'WinFsp.msi'
$installer = Join-Path ([Environment]::SystemDirectory) 'msiexec.exe'
try {
    $process = Start-Process -FilePath $installer -Verb RunAs -Wait -PassThru -ArgumentList "/i `"$msi`" /passive /norestart"
    exit $process.ExitCode
} catch {
    exit 1
}
