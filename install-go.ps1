# Kept for old links: the Go version is the product now, install.ps1 installs it. Same parameters.
#   irm https://raw.githubusercontent.com/StarmanMartin/ChemAssistent/main/install-go.ps1 | iex
# Keep this file ASCII-only (PowerShell 5.1). Never use "exit".
param(
    [string]$Package = "",
    [switch]$NoAutostart,
    [switch]$WithJupyter
)
function Install-ChemAssistentForward([string]$Package, [bool]$NoAutostart, [bool]$WithJupyter) {
    $here = if ($PSScriptRoot) { $PSScriptRoot } else { "" }
    $script = if ($here) { Join-Path $here "install.ps1" } else { "" }
    if (-not ($script -and (Test-Path $script))) {
        $repo = if ($env:CHEM_ASSISTENT_REPO) { $env:CHEM_ASSISTENT_REPO } else { "https://github.com/StarmanMartin/ChemAssistent" }
        $repo = ($repo -replace "^https://github.com/", "") -replace "\.git$", ""
        $ref = if ($env:CHEM_ASSISTENT_REF) { $env:CHEM_ASSISTENT_REF } else { "main" }
        $script = Join-Path ([IO.Path]::GetTempPath()) ("chem-assistent-install-" + [Guid]::NewGuid().ToString("N") + ".ps1")
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        Invoke-WebRequest -UseBasicParsing -Uri "https://raw.githubusercontent.com/$repo/$ref/install.ps1" -OutFile $script
    }
    $arguments = @{}
    if ($Package) { $arguments["Package"] = $Package }
    if ($NoAutostart) { $arguments["NoAutostart"] = $true }
    if ($WithJupyter) { $arguments["WithJupyter"] = $true }
    & $script @arguments
}
Install-ChemAssistentForward -Package $Package -NoAutostart ([bool]$NoAutostart) -WithJupyter ([bool]$WithJupyter)
