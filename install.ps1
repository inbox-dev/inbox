<#
.SYNOPSIS
Installs the Inbox single binary on Windows.
.DESCRIPTION
Downloads the selected release and verifies its SHA-256 checksum before installing.
Use -FromSource beside a source checkout to build with Go.
Set -ReleaseUrl or $env:INBOX_RELEASE_URL to override the release download directory.
#>
[CmdletBinding()]
param(
    [ValidateNotNullOrEmpty()]
    [string]$Version = 'latest',
    [string]$Prefix = '',
    [string]$ReleaseUrl = $env:INBOX_RELEASE_URL,
    [switch]$FromSource
)

$ErrorActionPreference = 'Stop'
if ([string]::IsNullOrWhiteSpace($Prefix)) {
    if ($env:LOCALAPPDATA) {
        $Prefix = Join-Path $env:LOCALAPPDATA 'inbox\bin'
    } else {
        $Prefix = Join-Path $HOME '.local\bin'
    }
}

$PreviousProgress = $ProgressPreference
$Work = Join-Path ([IO.Path]::GetTempPath()) ("inbox-install-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $Work | Out-Null
try {
    $Binary = Join-Path $Work 'inbox.exe'
    if ($FromSource) {
        if (-not (Get-Command go -ErrorAction SilentlyContinue)) {
            throw 'Go is required for -FromSource.'
        }
        if (-not $PSScriptRoot -or -not (Test-Path -LiteralPath (Join-Path $PSScriptRoot 'go.mod'))) {
            throw 'Run -FromSource with install.ps1 in an Inbox source checkout.'
        }
        Push-Location -LiteralPath $PSScriptRoot
        $PreviousCgo = $env:CGO_ENABLED
        try {
            $env:CGO_ENABLED = '0'
            go build -trimpath -o $Binary ./cmd/inbox
            if ($LASTEXITCODE -ne 0) { throw 'Go build failed.' }
        } finally {
            $env:CGO_ENABLED = $PreviousCgo
            Pop-Location
        }
    } else {
        # Windows PowerShell 5.1 defaults to TLS 1.0/1.1, which GitHub rejects.
        if ($PSVersionTable.PSVersion.Major -lt 6) {
            [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
        }
        $ProgressPreference = 'SilentlyContinue'

        $RuntimeInfo = 'System.Runtime.InteropServices.RuntimeInformation' -as [type]
        if ($RuntimeInfo) {
            $Machine = $RuntimeInfo::OSArchitecture.ToString()
        } elseif ($env:PROCESSOR_ARCHITEW6432) {
            $Machine = $env:PROCESSOR_ARCHITEW6432
        } else {
            $Machine = $env:PROCESSOR_ARCHITECTURE
        }
        switch ($Machine) {
            'X64'   { $Arch = 'amd64' }
            'AMD64' { $Arch = 'amd64' }
            'ARM64' { $Arch = 'arm64' }
            default { throw "Inbox requires amd64 or arm64 Windows (detected '$Machine')." }
        }
        $Asset = "inbox-windows-$Arch.exe"
        if (-not [string]::IsNullOrWhiteSpace($ReleaseUrl)) {
            $Url = $ReleaseUrl.TrimEnd('/')
        } else {
            $Release = 'https://github.com/inbox-dev/inbox/releases'
            $Url = if ($Version -ceq 'latest') {
                "$Release/latest/download"
            } else {
                "$Release/download/$([uri]::EscapeDataString($Version))"
            }
        }
        $Manifest = Join-Path $Work 'checksums.txt'
        Invoke-WebRequest -UseBasicParsing -Uri "$Url/$Asset" -OutFile $Binary
        Invoke-WebRequest -UseBasicParsing -Uri "$Url/checksums.txt" -OutFile $Manifest
        $Pattern = '^([0-9a-fA-F]{64})\s+\*?' + [regex]::Escape($Asset) + '\s*$'
        $Expected = @(Get-Content -LiteralPath $Manifest | ForEach-Object {
            if ($_ -cmatch $Pattern) { $Matches[1] }
        })
        if ($Expected.Count -ne 1) { throw "Missing or invalid SHA-256 entry for $Asset." }
        $Actual = (Get-FileHash -LiteralPath $Binary -Algorithm SHA256).Hash
        if ($Actual -ine $Expected[0]) { throw "SHA-256 mismatch for $Asset." }
    }

    $Prefix = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Prefix)
    [IO.Directory]::CreateDirectory($Prefix) | Out-Null
    $Destination = Join-Path $Prefix 'inbox.exe'
    if (Test-Path -LiteralPath $Destination -PathType Container) {
        throw "Destination is a directory: $Destination"
    }
    $Staged = Join-Path $Prefix (".inbox-" + [guid]::NewGuid().ToString('N') + ".tmp")
    try {
        Copy-Item -LiteralPath $Binary -Destination $Staged -Force
        Move-Item -LiteralPath $Staged -Destination $Destination -Force
    } finally {
        if (Test-Path -LiteralPath $Staged) {
            Remove-Item -LiteralPath $Staged -Force -ErrorAction SilentlyContinue
        }
    }
    Write-Output "Installed Inbox to $Destination"
    $PathEntries = $env:Path -split ';' | ForEach-Object { $_.Trim('"').TrimEnd('\', '/') }
    if ($PathEntries -notcontains $Prefix.TrimEnd('\', '/')) {
        Write-Output "Add $Prefix to your user PATH to run inbox from any directory."
    }
    Write-Output "Run 'inbox init' to detect your harness (codex / agy / grok / pi) and set up your workspace."
} finally {
    $ProgressPreference = $PreviousProgress
    Remove-Item -LiteralPath $Work -Recurse -Force -ErrorAction SilentlyContinue
}
