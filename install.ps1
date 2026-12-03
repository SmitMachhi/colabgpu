$ErrorActionPreference = "Stop"

$arch = if ([System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture -eq [System.Runtime.InteropServices.Architecture]::Arm64) { "arm64" } else { "amd64" }
$asset = "colabllm_windows_${arch}.exe"
$url = "https://github.com/SmitMachhi/colabllm/releases/latest/download/$asset"

$binDir = Join-Path $env:LOCALAPPDATA "colabllm\bin"
New-Item -ItemType Directory -Force -Path $binDir | Out-Null
$dest = Join-Path $binDir "colabllm.exe"

Write-Host "Downloading $asset..."
Invoke-WebRequest -Uri $url -OutFile $dest -UseBasicParsing

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (-not ($userPath -split ";" | Where-Object { $_ -eq $binDir })) {
    $newPath = if ($userPath) { "$userPath;$binDir" } else { $binDir }
    [Environment]::SetEnvironmentVariable("Path", $newPath, "User")
    $env:Path = "$env:Path;$binDir"
    Write-Host "Added $binDir to user PATH."
}

& $dest version
Write-Host "Run: colabllm status --gpu T4,L4,A100,G4 --cu 200"
