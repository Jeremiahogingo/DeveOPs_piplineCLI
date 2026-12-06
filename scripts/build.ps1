[CmdletBinding()]
param(
    [string]$Version = "0.1.0-dev",
    [string]$Output = "devops.exe"
)

$ErrorActionPreference = "Stop"

$commit = "unknown"
try {
    $commit = (git rev-parse --short HEAD 2>$null).Trim()
    if (-not $commit) { $commit = "unknown" }
} catch {
    Write-Verbose "Git metadata is unavailable; using commit=unknown."
}

$buildDate = (Get-Date).ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ")
$module = "github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo"
$ldflags = "-X $module.Version=$Version -X $module.Commit=$commit -X $module.BuildDate=$buildDate"

Write-Host "Building DevOps Pipeline CLI $Version ($commit)"
go build -trimpath -ldflags $ldflags -o $Output ./cmd/devops
if ($LASTEXITCODE -ne 0) {
    throw "Go build failed with exit code $LASTEXITCODE"
}

Write-Host "Build complete: $Output"
