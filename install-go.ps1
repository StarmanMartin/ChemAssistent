# Install or update the Go version of ChemAssistent for the current Windows user (opt-in; install.ps1
# still installs the Python version).
#
# The app is one self-contained folder (the Go program with GTK 3, built by
# .github/workflows/go-release.yml, go\build\windows\build.sh). This script only unpacks it to
# %LOCALAPPDATA%\ChemAssistentGo and creates Start-menu shortcuts: no admin rights, no MSYS2, no Python,
# no git, nothing on PATH or in the registry. Safe to re-run: it replaces the app with the newest
# build, keeps the config and starts the app again.
#
# Only one ChemAssistent runs at a time: the Python app (if installed) is stopped, and the Start-menu
# and Startup shortcuts of the same names now start the Go app. Config, passwords (Credential Manager),
# history, lessons and jobs are shared by both apps and stay untouched; the Python app's folder stays
# where it is. To switch back, run install.ps1 again.
#
#   powershell -ExecutionPolicy Bypass -File install-go.ps1 [-Package <zip>] [-NoAutostart] [-WithJupyter]
#   -WithJupyter also sets up a local JupyterLab in a Docker/Podman container (without one it only
#   says how to install it)
#
# One file is enough, e.g. in PowerShell
#   irm https://raw.githubusercontent.com/StarmanMartin/ChemAssistent/main/install-go.ps1 | iex
# It downloads the build of the GitHub release "go-<branch>" (made by .github/workflows/go-release.yml
# from main). CHEM_ASSISTENT_REPO and CHEM_ASSISTENT_REF choose another repository or published ref.
# -Package installs a zip built with go\build\windows\build.sh instead.
#
# Keep this file ASCII-only: PowerShell 5.1 reads files without a BOM in the ANSI code page.
# Never use "exit": under iex it would close the user's shell.

param(
    [string]$Package = "",
    [switch]$NoAutostart,
    [switch]$WithJupyter
)

# A function, so the preferences below do not leak into the user's shell
# when the script runs through iex.
function Install-ChemAssistentGo([string]$Package, [bool]$NoAutostart, [bool]$WithJupyter) {
    $ErrorActionPreference = "Stop"
    # Invoke-WebRequest of PowerShell 5.1 is very slow with a progress bar.
    $ProgressPreference = "SilentlyContinue"

    $AppName = "chem-assistent"
    $Repo = if ($env:CHEM_ASSISTENT_REPO) { $env:CHEM_ASSISTENT_REPO } else { "https://github.com/StarmanMartin/ChemAssistent" }
    $DefaultRef = 'main'
    $Ref = if ($env:CHEM_ASSISTENT_REF) { $env:CHEM_ASSISTENT_REF } else { $DefaultRef }
    $Tag = "go-" + ($Ref -replace "/", "-")
    $Asset = "ChemAssistentGo-windows-x64.zip"
    $AppDir = Join-Path $env:LOCALAPPDATA "ChemAssistentGo"
    $NewDir = "$AppDir.new"
    # The Python app's folder (install.ps1): only looked at, never changed.
    $PythonAppDir = Join-Path $env:LOCALAPPDATA "Programs\$AppName"
    $ConfigDir = Join-Path $env:APPDATA $AppName
    $ConfigFile = Join-Path $ConfigDir "config.json"
    $StateDir = Join-Path $env:LOCALAPPDATA $AppName
    $PidFile = Join-Path $StateDir "app.pid"
    $Programs = Join-Path $env:APPDATA "Microsoft\Windows\Start Menu\Programs"
    $Startup = Join-Path $Programs "Startup"
    $AppExe = Join-Path $AppDir "ChemAssistentGo.exe"
    $ConsoleExe = Join-Path $AppDir "chem-assistent-console.exe"
    $TempDir = Join-Path ([IO.Path]::GetTempPath()) ("chem-assistent-go-" + [Guid]::NewGuid().ToString("N"))

    try {
        # --- The build --------------------------------------------------------------
        if ($Package) {
            $zip = (Resolve-Path $Package).Path
        } else {
            New-Item -ItemType Directory -Force -Path $TempDir | Out-Null
            $zip = Join-Path $TempDir $Asset
            $url = "$Repo/releases/download/$Tag/$Asset"
            Write-Host "Downloading ChemAssistent Go ($Tag) from $url ..."
            # PowerShell 5.1 does not offer TLS 1.2 by default.
            [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
            try {
                Invoke-WebRequest -UseBasicParsing -Uri $url -OutFile $zip
            } catch {
                throw ("Could not download $url ($($_.Exception.Message)). The GitHub workflow " +
                    "'Go release' publishes it from the branch 'main' (or when started by hand); check that it has run.")
            }
            # The workflow publishes the SHA-256 of the zip next to it.
            $expected = $null
            try {
                $sumFile = Join-Path $TempDir "$Asset.sha256"
                Invoke-WebRequest -UseBasicParsing -Uri "$url.sha256" -OutFile $sumFile
                $expected = ((Get-Content $sumFile -Raw).Trim() -split "\s+")[0].ToLowerInvariant()
            } catch {
                Write-Warning "No checksum file next to the download; the zip is not verified."
            }
            if ($expected) {
                $actual = (Get-FileHash -Algorithm SHA256 -Path $zip).Hash.ToLowerInvariant()
                if ($actual -ne $expected) {
                    throw "The downloaded zip does not match its checksum (expected $expected, got $actual). Nothing was installed."
                }
            }
        }
        Unblock-File -Path $zip

        # Unpack next to the app (same drive, so it can be renamed into place);
        # a broken download leaves the installed app alone.
        Write-Host "Unpacking ..."
        Remove-Item $NewDir -Recurse -Force -ErrorAction SilentlyContinue
        New-Item -ItemType Directory -Force -Path $NewDir | Out-Null
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::ExtractToDirectory($zip, $NewDir)
        if (-not (Test-Path (Join-Path $NewDir "ChemAssistentGo.exe"))) {
            throw "$zip is not a ChemAssistent Go build (it has no ChemAssistentGo.exe)."
        }

        # --- Stop the running apps -------------------------------------------------------
        # Only one ChemAssistent at a time: the Python app (its PID file, or anything running from its
        # folder), an older Go app, and everything else running from the Go folder (settings, bridge).
        $wasRunning = $false
        if (Test-Path $PidFile) {
            $oldPid = (Get-Content $PidFile -Raw).Trim()
            $process = Get-Process -Id $oldPid -ErrorAction SilentlyContinue
            if ($process -and ($process.ProcessName -like "python*" -or $process.ProcessName -like "ChemAssistent*")) {
                Write-Host "Stopping the running ChemAssistent (pid $oldPid) ..."
                Stop-Process -Id $oldPid -Force
                $process.WaitForExit(5000) | Out-Null
                $wasRunning = $true
            }
            Remove-Item $PidFile -Force -ErrorAction SilentlyContinue
        }
        foreach ($dir in @($AppDir, $PythonAppDir)) {
            Get-Process -ErrorAction SilentlyContinue | Where-Object {
                try { $_.Path -and $_.Path.StartsWith($dir + "\", [System.StringComparison]::OrdinalIgnoreCase) }
                catch { $false }
            } | ForEach-Object {
                Write-Host "Stopping running ChemAssistent (pid $($_.Id)) ..."
                Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue
                $_.WaitForExit(5000) | Out-Null
                $wasRunning = $true
            }
        }

        # --- Replace the application ------------------------------------------------------
        Write-Host "Installing to $AppDir ..."
        if (Test-Path $AppDir) {
            Remove-Item $AppDir -Recurse -Force -ErrorAction SilentlyContinue
            if (Test-Path $AppDir) {
                # Antivirus may hold a file briefly; try once more.
                Start-Sleep -Seconds 3
                Remove-Item $AppDir -Recurse -Force -ErrorAction SilentlyContinue
            }
            if (Test-Path $AppDir) {
                throw ("Could not delete the old version in $AppDir - a file in it is still in use. " +
                    "Close ChemAssistent (right-click the tray icon > Quit) and run this script again.")
            }
        }
        Move-Item $NewDir $AppDir
        $buildInfo = Join-Path $AppDir "build.json"
        if (Test-Path $buildInfo) {
            $info = Get-Content $buildInfo -Raw | ConvertFrom-Json
            Write-Host "Build: app $($info.app_commit), built $($info.built), $($info.go), GTK $($info.gtk)"
        }

        # --- Configuration -----------------------------------------------------------------
        # The AI endpoint (default: the KI-Toolbox) and its token live in the app config (shared
        # with the Python app). setup-ai takes KI_TOOLBOX_API_KEY, where older installs put it,
        # or asks for the key.
        $createdConfig = -not (Test-Path $ConfigFile)
        $key = [Environment]::GetEnvironmentVariable("KI_TOOLBOX_API_KEY", "User")
        if ($key -and -not $env:KI_TOOLBOX_API_KEY) { $env:KI_TOOLBOX_API_KEY = $key }
        Remove-Variable key
        try {
            & $ConsoleExe setup-ai
        } catch {
            throw ("Windows refused to start $ConsoleExe ($($_.Exception.Message)). If it mentions an " +
                "application control policy, Smart App Control blocks the unsigned app; see the README.")
        }
        if ($LASTEXITCODE -ne 0) { Write-Warning "Could not set up the AI endpoint in $ConfigFile." }

        # --- Optional local JupyterLab (T17) -----------------------------------------------
        if ($WithJupyter) {
            if ((Get-Command docker -ErrorAction SilentlyContinue) -or (Get-Command podman -ErrorAction SilentlyContinue)) {
                Write-Host "Setting up JupyterLab in a container (the first start downloads about 1 GB) ..."
                & $ConsoleExe jupyter-container start
                if ($LASTEXITCODE -ne 0) {
                    Write-Warning "JupyterLab did not start; try later: `"$ConsoleExe`" jupyter-container start"
                }
            } else {
                Write-Host "No Docker or Podman found, so no local JupyterLab was set up."
                Write-Host "Install Docker Desktop or Podman, then run: `"$ConsoleExe`" jupyter-container start"
            }
        }

        # --- Shortcuts ----------------------------------------------------------------------
        # The same names as install.ps1 uses: the Go app takes them over, so a login starts one app.
        $Shell = New-Object -ComObject WScript.Shell
        $IconFile = Join-Path $AppDir "chem-assistent.ico"
        function New-Shortcut([string]$Path, [string]$Arguments, [string]$Description) {
            $link = $Shell.CreateShortcut($Path)
            $link.TargetPath = $AppExe
            $link.Arguments = $Arguments
            $link.WorkingDirectory = $AppDir
            $link.Description = $Description
            if (Test-Path $IconFile) { $link.IconLocation = $IconFile } else { $link.IconLocation = "$AppExe,0" }
            $link.Save()
        }
        New-Shortcut (Join-Path $Programs "ChemAssistent.lnk") "--show" "Ask Chemotion"
        New-Shortcut (Join-Path $Programs "ChemAssistent Settings.lnk") "--settings" "Configure ChemAssistent"
        $StartupLink = Join-Path $Startup "ChemAssistent.lnk"
        if ($NoAutostart) {
            # The Python app's autostart would start the wrong app: remove it in any case.
            Remove-Item $StartupLink -Force -ErrorAction SilentlyContinue
        } else {
            New-Shortcut $StartupLink "" "ChemAssistent in the tray"
        }

        Start-Process -FilePath $AppExe -WorkingDirectory $AppDir
        if ($wasRunning) { Write-Host "Restarted ChemAssistent (Go version)." } else { Write-Host "Started ChemAssistent (Go version)." }

        Write-Host ""
        Write-Host "Installed."
        if ($createdConfig) {
            Write-Host "Created $ConfigFile - set URL, user and password in the settings."
        }
        if (Test-Path $PythonAppDir) {
            Write-Host "The Python version in $PythonAppDir was stopped and left in place; run install.ps1 to switch back."
        }
        Write-Host "Settings:  'ChemAssistent Settings' in the Start menu"
        Write-Host "Use:       click the Chemotion icon in the tray, or 'ChemAssistent' in the Start menu$(if (-not $NoAutostart) { ' (starts at login)' })"
        Write-Host "Remove:    powershell -ExecutionPolicy Bypass -File `"$(Join-Path $AppDir 'uninstall-go.ps1')`""
    } finally {
        Remove-Item $TempDir -Recurse -Force -ErrorAction SilentlyContinue
        Remove-Item $NewDir -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Install-ChemAssistentGo -Package $Package -NoAutostart ([bool]$NoAutostart) -WithJupyter ([bool]$WithJupyter)
