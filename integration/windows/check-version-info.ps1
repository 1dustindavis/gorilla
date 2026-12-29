param(
    [Parameter(Mandatory)][string]$Path,
    [Parameter(Mandatory)][string]$Tag
)

$ErrorActionPreference = "Stop"
$version = $Tag -replace '^v', ''
$expected = [version]"$version.0"
$exe = Get-Item -LiteralPath $Path
$info = $exe.VersionInfo
if ($info.FileVersionRaw -ne $expected -or $info.ProductVersionRaw -ne $expected -or
    $info.FileVersion -cne $version -or $info.ProductVersion -cne $version) {
    throw "Expected $expected for $Path. Found file $($info.FileVersion) ($($info.FileVersionRaw)), product $($info.ProductVersion) ($($info.ProductVersionRaw))."
}
if ($info.ProductName -cne "Gorilla" -or $info.CompanyName -cne "Gorilla" -or
    $info.OriginalFilename -cne "gorilla.exe" -or [string]::IsNullOrWhiteSpace($info.FileDescription)) {
    throw "Missing or unexpected Gorilla file properties on $Path"
}
$reported = & $exe.FullName -version
if ($LASTEXITCODE -ne 0 -or $reported -cne "gorilla $Tag") {
    throw "Expected CLI version $Tag, got '$reported'"
}
Write-Host "Verified Gorilla $Tag and Windows file and product versions $expected"
