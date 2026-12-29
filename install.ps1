# cfcode CLI installer — Windows (PowerShell)
# Pakai: irm https://raw.githubusercontent.com/cfrouter/cfcode/main/install.ps1 | iex
$ErrorActionPreference = "Stop"
$repo = "cfrouter/cfcode"
$ver = if ($env:CFCODE_VERSION) { $env:CFCODE_VERSION } else { "latest" }

$rawArch = ""
try { $rawArch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString() } catch { $rawArch = "" }
if (-not $rawArch) {
  $rawArch = $env:PROCESSOR_ARCHITEW6432
  if (-not $rawArch) { $rawArch = $env:PROCESSOR_ARCHITECTURE }
}
$arch = switch -Regex ($rawArch) {
  "^(X64|AMD64)$" { "amd64" }
  "^(Arm64|ARM64)$" { "arm64" }
  default { throw "arsitektur tidak didukung: $rawArch" }
}
$asset = "cfcode-windows-$arch.exe"
if ($ver -eq "latest") {
  $base = "https://github.com/$repo/releases/latest/download"
} else {
  $base = "https://github.com/$repo/releases/download/$ver"
}
$dir = Join-Path $env:LOCALAPPDATA "cfcode"
New-Item -ItemType Directory -Force -Path $dir | Out-Null
$dest = Join-Path $dir "cfcode.exe"
$tmp = "$dest.tmp"

Write-Host "mengunduh $asset ..."
Invoke-WebRequest -Uri "$base/$asset" -OutFile $tmp
$sumsTmp = Join-Path $env:TEMP "cfcode-SHA256SUMS.txt"
Invoke-WebRequest -Uri "$base/SHA256SUMS" -OutFile $sumsTmp

# Verifikasi tanda tangan Ed25519 bila sig + openssl tersedia (trust anchor sama
# dengan release-pubkey.pem).
$sigTmp = Join-Path $env:TEMP "cfcode-SHA256SUMS.sig"
$pubTmp = Join-Path $env:TEMP "cfcode-release-pubkey.pem"
@"
-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEA8jlraC9U08YRWtQTX94eUDuCakoYiQx8U82g26EFvzI=
-----END PUBLIC KEY-----
"@ | Set-Content -Encoding ascii -Path $pubTmp
$openssl = Get-Command openssl -ErrorAction SilentlyContinue
try {
  Invoke-WebRequest -Uri "$base/SHA256SUMS.sig" -OutFile $sigTmp -ErrorAction Stop
  if ($openssl) {
    & $openssl.Source pkeyutl -verify -rawin -pubin -inkey $pubTmp -in $sumsTmp -sigfile $sigTmp | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "SIGNATURE MISMATCH untuk SHA256SUMS" }
    Write-Host "tanda tangan OK"
  } else {
    Write-Warning "openssl tidak ada - tanda tangan SHA256SUMS tidak diverifikasi"
  }
} catch {
  if ($_.Exception.Message -like "*SIGNATURE MISMATCH*") { throw }
  Write-Warning "SHA256SUMS.sig tidak tersedia - hanya checksum yang diverifikasi"
}

$expected = (Get-Content $sumsTmp | Where-Object { ($_ -split "\s+")[1] -eq $asset } | Select-Object -First 1)
if (-not $expected) { Remove-Item $tmp -ErrorAction SilentlyContinue; throw "checksum untuk $asset tidak ada di SHA256SUMS" }
$expectedHash = ($expected -split "\s+")[0].ToLower()
$actualHash = (Get-FileHash -Algorithm SHA256 -Path $tmp).Hash.ToLower()
if ($actualHash -ne $expectedHash) {
  Remove-Item $tmp -ErrorAction SilentlyContinue
  throw "CHECKSUM MISMATCH untuk $asset (expected $expectedHash, actual $actualHash)"
}
Write-Host "checksum OK"

Move-Item -Force -Path $tmp -Destination $dest

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not ($userPath -split ';' | Where-Object { $_ -eq $dir })) {
  $newPath = if ([string]::IsNullOrWhiteSpace($userPath)) { $dir } else { "$userPath;$dir" }
  [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
  $env:Path = "$env:Path;$dir"
}
& $dest --version
Write-Host ""
Write-Host "terpasang: $dest"
Write-Host "buka terminal baru, lalu jalankan:  cfcode setup"
