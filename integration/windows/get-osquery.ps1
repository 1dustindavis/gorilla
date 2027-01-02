# Pinned test-only osquery distribution, shared by reporting and service CI.
$ErrorActionPreference = 'Stop'
$archive = Join-Path $env:RUNNER_TEMP 'osquery.zip'
Invoke-WebRequest 'https://github.com/osquery/osquery/releases/download/5.24.1/osquery-5.24.1.windows_x86_64.zip' -OutFile $archive
if ((Get-FileHash $archive -Algorithm SHA256).Hash -ne 'a71d6d3f57b9fb051988c341fd5186c548fcf83bc94f73cc2cc0a83d702391e9') {
    throw 'Unexpected osquery archive hash'
}
Expand-Archive $archive -DestinationPath $env:RUNNER_TEMP -Force
$dir = Join-Path $env:RUNNER_TEMP 'osquery-5.24.1.windows_x86_64\Program Files\osquery'
"GORILLA_OSQUERYI=$(Join-Path $dir 'osqueryi.exe')" >> $env:GITHUB_ENV
