param(
    [Parameter(Mandatory = $true)]
    [ValidateSet("launch", "doctor", "run", "cleanup")]
    [string]$Action,

    [string]$RunId = "default",
    [string]$CmdLine = "",
    [string]$Stdin = "",
    [string]$EvidenceName = "step"
)

$ErrorActionPreference = "Stop"
$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..\..\..\..")).Path
$Scratch = Join-Path $env:TEMP ("colabllm-verify-" + $RunId)
$Bin = Join-Path $Scratch "colabllm.exe"
$AppDataDir = Join-Path $Scratch "appdata"
$EvidenceDir = Join-Path $RepoRoot (".verify-evidence\" + $RunId)

function Save-Evidence($Name, $CmdStr, $ExitCode, $StdOut, $StdErr) {
    New-Item -ItemType Directory -Force -Path $EvidenceDir | Out-Null
    $safe = ($Name -replace "[^a-zA-Z0-9._-]", "_")
    $path = Join-Path $EvidenceDir ($safe + ".txt")
    $body = @(
        "Timestamp: " + (Get-Date -Format "o")
        "Command:   " + $CmdStr
        "ExitCode:  " + $ExitCode
        "--- STDOUT ---"
        $StdOut
        "--- STDERR ---"
        $StdErr
    ) -join "`r`n"
    Set-Content -Path $path -Value $body -Encoding UTF8
    return $path
}

function Invoke-Isolated($CliCmdLine, $InputText) {
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $Bin
    $psi.Arguments = $CliCmdLine
    $psi.UseShellExecute = $false
    $psi.RedirectStandardInput = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.WorkingDirectory = $RepoRoot
    $psi.EnvironmentVariables["APPDATA"] = $AppDataDir
    $psi.EnvironmentVariables["HOME"] = $AppDataDir
    $psi.EnvironmentVariables["XDG_CONFIG_HOME"] = $AppDataDir
    $psi.EnvironmentVariables["NO_COLOR"] = "1"

    $proc = [System.Diagnostics.Process]::Start($psi)
    if ($InputText -ne "") { $proc.StandardInput.Write($InputText) }
    $proc.StandardInput.Close()
    $out = $proc.StandardOutput.ReadToEnd()
    $err = $proc.StandardError.ReadToEnd()
    $proc.WaitForExit()
    return @{ ExitCode = $proc.ExitCode; StdOut = $out; StdErr = $err; Cmd = ($Bin + " " + $psi.Arguments).Trim() }
}

switch ($Action) {
    "launch" {
        New-Item -ItemType Directory -Force -Path $AppDataDir | Out-Null
        New-Item -ItemType Directory -Force -Path $EvidenceDir | Out-Null
        Push-Location $RepoRoot
        try {
            & go build -o $Bin ./cmd/colabllm
            if ($LASTEXITCODE -ne 0) { throw "go build failed" }
        } finally {
            Pop-Location
        }
        $ver = Invoke-Isolated "version" ""
        Write-Output ("READY  RunId={0}  Bin={1}  AppData={2}  Version={3}" -f $RunId, $Bin, $AppDataDir, $ver.StdOut.Trim())
    }
    "doctor" {
        if (-not (Test-Path $Bin)) { throw "Missing $Bin (run -Action launch -RunId $RunId first)" }
        $v = Invoke-Isolated "version" ""
        $d = Invoke-Isolated "doctor --plain" ""
        $p = Save-Evidence "doctor" $d.Cmd $d.ExitCode $d.StdOut $d.StdErr
        Write-Output $v.StdOut.Trim()
        Write-Output $d.StdOut
        Write-Output ("Evidence: " + $p)
    }
    "run" {
        if (-not (Test-Path $Bin)) { throw "Missing $Bin (run -Action launch -RunId $RunId first)" }
        $res = Invoke-Isolated $CmdLine $Stdin
        $p = Save-Evidence $EvidenceName $res.Cmd $res.ExitCode $res.StdOut $res.StdErr
        if ($res.StdOut) { Write-Output $res.StdOut }
        if ($res.StdErr) { Write-Output $res.StdErr }
        Write-Output ("ExitCode={0} Evidence={1}" -f $res.ExitCode, $p)
    }
    "cleanup" {
        if (Test-Path $Scratch) {
            Remove-Item -Recurse -Force $Scratch
        }
        Write-Output ("Cleaned scratch {0}; preserved evidence at {1}" -f $Scratch, $EvidenceDir)
    }
}
