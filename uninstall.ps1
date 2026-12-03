# Remove ChemAssistent (the Go version, and a leftover Python version's folder) for the current Windows
# user. Keeps the config, the secrets and the history.
#
#   powershell -ExecutionPolicy Bypass -File uninstall.ps1
#
# Keep this file ASCII-only (PowerShell 5.1).

$ErrorActionPreference = "Stop"

$AppName = "chem-assistent"
$AppDir = Join-Path $env:LOCALAPPDATA "ChemAssistentGo"
$PythonAppDir = Join-Path $env:LOCALAPPDATA "Programs\$AppName"
$ConfigDir = Join-Path $env:APPDATA $AppName
$StateDir = Join-Path $env:LOCALAPPDATA $AppName
$PidFile = Join-Path $StateDir "app.pid"
$Programs = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs"

# Everything running from the app folders (the app, the settings, a bridge for a CLI agent).
foreach ($dir in @($AppDir, $PythonAppDir)) {
    Get-Process -ErrorAction SilentlyContinue | Where-Object {
        try { $_.Path -and $_.Path.StartsWith($dir + "\", [System.StringComparison]::OrdinalIgnoreCase) }
        catch { $false }
    } | ForEach-Object {
        Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
        $_.WaitForExit(5000) | Out-Null
    }
}
if (Test-Path $PidFile) {
    $oldPid = (Get-Content $PidFile -Raw).Trim()
    if (-not (Get-Process -Id $oldPid -ErrorAction SilentlyContinue)) {
        Remove-Item $PidFile -Force -ErrorAction SilentlyContinue
    }
}

# The shortcuts: remove the ones that start the Go app or a Python version's folder.
$Shell = New-Object -ComObject WScript.Shell
foreach ($path in @(
    (Join-Path $Programs "ChemAssistent.lnk"),
    (Join-Path $Programs "ChemAssistent Settings.lnk"),
    (Join-Path $Programs "Startup\ChemAssistent.lnk")
)) {
    if (Test-Path $path) {
        $target = $Shell.CreateShortcut($path).TargetPath
        if ($target -and ($target.StartsWith($AppDir + "\", [System.StringComparison]::OrdinalIgnoreCase) -or
                $target.StartsWith($PythonAppDir + "\", [System.StringComparison]::OrdinalIgnoreCase))) {
            Remove-Item $path -Force -ErrorAction SilentlyContinue
        }
    }
}

# This script lives in the folder it removes, and the shell's working directory may be in it too:
# delete from a different one. Push/Pop, because a script's Set-Location stays in the caller's shell
# (a failing Pop-Location is ignored when the old location was inside the deleted folder).
Push-Location $env:TEMP
try {
    Remove-Item $AppDir -Recurse -Force -ErrorAction SilentlyContinue
    if (Test-Path $AppDir) {
        Write-Warning "Could not delete everything in $AppDir (this script itself is in it); delete the folder by hand."
    }

    # A Python version's folder (its executable is ChemAssistent.exe) goes too.
    if (Test-Path (Join-Path $PythonAppDir "ChemAssistent.exe")) {
        Remove-Item $PythonAppDir -Recurse -Force -ErrorAction SilentlyContinue
    }
} finally {
    try { Pop-Location -ErrorAction Stop } catch { }
}

Write-Host "Application removed."
Write-Host "Configuration was kept at:"
Write-Host "  $ConfigDir"
Write-Host "  and its passwords and tokens in the Credential Manager (Windows Credentials, ChemAssistent/...)"
Write-Host "The log and the conversation history (may be deleted):"
Write-Host "  $StateDir"
