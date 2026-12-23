param([Parameter(Mandatory = $true)][string]$Path)

$ErrorActionPreference = "Stop"
$archive = [System.IO.Compression.ZipFile]::OpenRead($Path)
try {
    $entry = $archive.GetEntry("AppxManifest.xml")
    if ($null -eq $entry) {
        throw "MSIX does not contain AppxManifest.xml at $Path"
    }
    $stream = $entry.Open()
    try {
        $manifest = [xml]::new()
        $manifest.Load($stream)
        return $manifest.Package.Identity
    } finally {
        $stream.Dispose()
    }
} finally {
    $archive.Dispose()
}
