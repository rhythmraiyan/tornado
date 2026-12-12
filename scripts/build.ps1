<#
  Builds Tornado on Windows:  dist\Tornado-Setup.exe
  Requirements: Go 1.24+ (https://go.dev/dl). Nothing else.
  Usage:  powershell -ExecutionPolicy Bypass -File scripts\build.ps1 [-Version 2.0.2] [-SkipTools]
#>
param([string]$Version = "2.1.2", [switch]$SkipTools)
$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent $PSScriptRoot
$Dist = Join-Path $Root "dist"
$Stage = Join-Path $Dist "Tornado"
$Cache = Join-Path $Root ".cache"
Remove-Item -Recurse -Force $Dist -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Force "$Stage\bin", "$Stage\extension", $Cache | Out-Null
$env:CGO_ENABLED = "0"; $env:GOOS = "windows"; $env:GOARCH = "amd64"

Write-Host "== Tornado.exe" -ForegroundColor Cyan
Push-Location "$Root\app"
go mod tidy
go build -trimpath -ldflags "-s -w -H windowsgui -X main.AppVersion=$Version" -o "$Stage\Tornado.exe" .
if ($LASTEXITCODE) { throw "app build failed" }
Pop-Location

Write-Host "== browser extensions" -ForegroundColor Cyan
# Browsers only accept 1-4 dot-separated numbers as an extension version, so a dev build
# like "2.2.0-dev.10" becomes "2.2.0.10"; the full version is kept in version_name (Chrome/Edge).
$ExtVersion = (([regex]::Matches($Version, '\d+') | Select-Object -First 4 | ForEach-Object { [int]$_.Value }) -join '.')
if ($ExtVersion -notmatch '^\d+(\.\d+){0,3}$') { throw "can't make an extension version from '$Version'" }
foreach ($b in @(@{n="chrome-edge"; m="manifest.chrome.json"}, @{n="firefox"; m="manifest.firefox.json"})) {
  $d = "$Stage\extension\$($b.n)"
  New-Item -ItemType Directory -Force "$d\icons" | Out-Null
  Copy-Item "$Root\extension\src\*" $d
  Copy-Item "$Root\extension\icons\*" "$d\icons"
  $m = Get-Content "$Root\extension\$($b.m)" -Raw | ConvertFrom-Json
  $m.version = $ExtVersion
  if ($b.n -eq "chrome-edge" -and $ExtVersion -ne $Version) {
    $m | Add-Member -NotePropertyName version_name -NotePropertyValue $Version -Force
  }
  $m | ConvertTo-Json -Depth 10 | Set-Content -Encoding UTF8 "$d\manifest.json"
}
Compress-Archive -Force "$Stage\extension\chrome-edge\*" "$Dist\tornado-extension-chrome-$Version.zip"
Compress-Archive -Force "$Stage\extension\firefox\*" "$Dist\tornado-extension-firefox-$Version.zip"

if (-not $SkipTools) {
  Write-Host "== video tools (yt-dlp, Deno, FFmpeg)" -ForegroundColor Cyan
  $ProgressPreference = "SilentlyContinue"
  Invoke-WebRequest "https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp.exe" -OutFile "$Stage\bin\yt-dlp.exe"
  if (-not (Test-Path "$Cache\deno.zip")) { Invoke-WebRequest "https://github.com/denoland/deno/releases/latest/download/deno-x86_64-pc-windows-msvc.zip" -OutFile "$Cache\deno.zip" }
  Expand-Archive -Force "$Cache\deno.zip" "$Cache\deno"; Copy-Item "$Cache\deno\deno.exe" "$Stage\bin\"
  if (-not (Test-Path "$Cache\ffmpeg.zip")) { Invoke-WebRequest "https://github.com/yt-dlp/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-win64-gpl.zip" -OutFile "$Cache\ffmpeg.zip" }
  Expand-Archive -Force "$Cache\ffmpeg.zip" "$Cache\ffmpeg"
  Copy-Item (Get-ChildItem -Recurse "$Cache\ffmpeg" -Filter ffmpeg.exe | Select-Object -First 1).FullName "$Stage\bin\"
}
Copy-Item "$Root\NOTICES.txt", "$Root\LICENSE" $Stage

Write-Host "== payload + installer" -ForegroundColor Cyan
Add-Type -AssemblyName System.IO.Compression.FileSystem
$payload = "$Root\setup\payload.zip"
Remove-Item $payload -ErrorAction SilentlyContinue
[System.IO.Compression.ZipFile]::CreateFromDirectory($Stage, $payload, [System.IO.Compression.CompressionLevel]::Optimal, $false)
Push-Location "$Root\setup"
go mod tidy
go build -trimpath -ldflags "-s -w -H windowsgui -X main.version=$Version" -o "$Dist\Tornado-Setup-$Version.exe" .
if ($LASTEXITCODE) { throw "setup build failed" }
Pop-Location
Get-FileHash "$Dist\Tornado-Setup-$Version.exe" -Algorithm SHA256 | ForEach-Object { "$($_.Hash.ToLower())  Tornado-Setup-$Version.exe" } | Set-Content "$Dist\SHA256SUMS.txt"
Write-Host "Done -> $Dist" -ForegroundColor Green
Get-ChildItem $Dist -File | Format-Table Name, Length
