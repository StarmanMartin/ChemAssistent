# Kept for old links: uninstall.ps1 removes the app now.
#   powershell -ExecutionPolicy Bypass -File uninstall-go.ps1
# Keep this file ASCII-only (PowerShell 5.1). Never use "exit".
$here = if ($PSScriptRoot) { $PSScriptRoot } else { "" }
$script = if ($here) { Join-Path $here "uninstall.ps1" } else { "" }
if (-not ($script -and (Test-Path $script))) {
    $repo = if ($env:CHEM_ASSISTENT_REPO) { $env:CHEM_ASSISTENT_REPO } else { "https://github.com/StarmanMartin/ChemAssistent" }
    $repo = ($repo -replace "^https://github.com/", "") -replace "\.git$", ""
    $ref = if ($env:CHEM_ASSISTENT_REF) { $env:CHEM_ASSISTENT_REF } else { "main" }
    $script = Join-Path ([IO.Path]::GetTempPath()) ("chem-assistent-uninstall-" + [Guid]::NewGuid().ToString("N") + ".ps1")
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    Invoke-WebRequest -UseBasicParsing -Uri "https://raw.githubusercontent.com/$repo/$ref/uninstall.ps1" -OutFile $script
}
& $script
