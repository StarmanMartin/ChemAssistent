# Remove the Go version of ChemAssistent for the current Windows user. Keeps the config, the secrets
# and the history (shared with the Python version), and does not touch the Python version.
#
#   powershell -ExecutionPolicy Bypass -File uninstall-go.ps1
#
# Keep this file ASCII-only (PowerShell 5.1).

$ErrorActionPreference = "Stop"

$AppName = "chem-assistent"
$AppDir = Join-Path $env:LOCALAPPDATA "ChemAssistentGo"
$ConfigDir = Join-Path $env:APPDATA $AppName
$StateDir = Join-Path $env:LOCALAPPDATA $AppName
$PidFile = Join-Path $StateDir "app.pid"
$Programs = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs"

# Everything running from the app folder (the app, the settings, a bridge for a CLI agent).
Get-Process -ErrorAction SilentlyContinue | Where-Object {
    try { $_.Path -and $_.Path.StartsWith($AppDir + "\", [System.StringComparison]::OrdinalIgnoreCase) }
    catch { $false }
} | ForEach-Object {
    Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
    $_.WaitForExit(5000) | Out-Null
}
if (Test-Path $PidFile) {
    $oldPid = (Get-Content $PidFile -Raw).Trim()
    if (-not (Get-Process -Id $oldPid -ErrorAction SilentlyContinue)) {
        Remove-Item $PidFile -Force -ErrorAction SilentlyContinue
    }
}

# The shortcuts have the Python version's names: remove only the ones that start the Go app.
$Shell = New-Object -ComObject WScript.Shell
foreach ($path in @(
    (Join-Path $Programs "ChemAssistent.lnk"),
    (Join-Path $Programs "ChemAssistent Settings.lnk"),
    (Join-Path $Programs "Startup\ChemAssistent.lnk")
)) {
    if (Test-Path $path) {
        $target = $Shell.CreateShortcut($path).TargetPath
        if ($target -and $target.StartsWith($AppDir + "\", [System.StringComparison]::OrdinalIgnoreCase)) {
            Remove-Item $path -Force -ErrorAction SilentlyContinue
        }
    }
}

# This script runs from inside the folder it removes: a copy of the shell keeps the files busy only
# until it ends, so delete from a different working directory.
Set-Location $env:TEMP
Remove-Item $AppDir -Recurse -Force -ErrorAction SilentlyContinue
if (Test-Path $AppDir) {
    Write-Warning "Could not delete everything in $AppDir (this script itself is in it); delete the folder by hand."
}

Write-Host "Go version removed."
Write-Host "Configuration was kept at:"
Write-Host "  $ConfigDir"
Write-Host "  and its passwords and tokens in the Credential Manager (Windows Credentials, ChemAssistent/...)"
Write-Host "The log and the conversation history (may be deleted):"
Write-Host "  $StateDir"
Write-Host "The Python version, if installed, was not changed; its Start-menu shortcuts are made again by install.ps1."
