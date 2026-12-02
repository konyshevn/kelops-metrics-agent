<#
.SYNOPSIS
  Installs or updates kelops-metrics-agent on Windows. Run it as Administrator from the unpacked distribution folder.

.DESCRIPTION
  Everything lives in one folder next to the binary (default: C:\Program Files\kelops-metrics-agent):
  kelops-metrics-agent.exe, metrics-agent.yaml (the config), checks.d (custom metrics), agent.log.
  The agent runs as a Task Scheduler task "KelopsMetricsAgent" (at startup, as SYSTEM, restarted on failure).

  First install:   .\install.ps1 -Key klp_...        (-Endpoint https://... is optional)
  Update:          download the new distribution, unpack it and run  .\install.ps1
  It replaces the binary and config.example.yaml and restarts the agent. An existing config is never modified.
  Uninstall:       .\install.ps1 -Uninstall            (files stay in the install folder)
#>
[CmdletBinding()]
param(
    [string]$Key,
    [string]$Endpoint,
    [string]$InstallDir = (Join-Path $env:ProgramFiles 'kelops-metrics-agent'),
    [switch]$Uninstall
)

$ErrorActionPreference = 'Stop'
$TaskName   = 'KelopsMetricsAgent'
$ExeName    = 'kelops-metrics-agent.exe'
$ConfigName = 'metrics-agent.yaml'
$Source     = $PSScriptRoot

$identity = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
if (-not $identity.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Run this script as Administrator.'
}

function Stop-Agent {
    if (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue) {
        Stop-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue
    }
    Get-Process -Name 'kelops-metrics-agent' -ErrorAction SilentlyContinue | Stop-Process -Force
    Start-Sleep -Seconds 1
}

if ($Uninstall) {
    Stop-Agent
    if (Get-ScheduledTask -TaskName $TaskName -ErrorAction SilentlyContinue) {
        Unregister-ScheduledTask -TaskName $TaskName -Confirm:$false
    }
    Write-Host "kelops-metrics-agent stopped and removed from Task Scheduler. Files are left in $InstallDir."
    return
}

if (-not (Test-Path (Join-Path $Source $ExeName))) {
    throw "$ExeName not found next to install.ps1. Run the script from the unpacked distribution folder."
}

$configPath = Join-Path $InstallDir $ConfigName
if (-not (Test-Path $configPath) -and -not $Key) {
    throw 'First install: -Key is required (for example: .\install.ps1 -Key klp_...).'
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
New-Item -ItemType Directory -Force -Path (Join-Path $InstallDir 'checks.d') | Out-Null

Stop-Agent

Copy-Item -Path (Join-Path $Source $ExeName) -Destination $InstallDir -Force
if (Test-Path (Join-Path $Source 'config.example.yaml')) {
    Copy-Item -Path (Join-Path $Source 'config.example.yaml') -Destination $InstallDir -Force
}
if (Test-Path (Join-Path $Source 'examples')) {
    Copy-Item -Path (Join-Path $Source 'examples') -Destination $InstallDir -Recurse -Force
}

if (Test-Path $configPath) {
    Write-Host "Config left unchanged: $configPath (new options are described in config.example.yaml)"
} else {
    $lines = @("api_key: `"$Key`"")
    if ($Endpoint) { $lines += "endpoint: `"$Endpoint`"" }
    $lines += 'log_file: agent.log'
    $lines += 'checks:'
    $lines += '  dir: checks.d'
    # UTF-8 without BOM
    [System.IO.File]::WriteAllLines($configPath, $lines, (New-Object System.Text.UTF8Encoding($false)))
    Write-Host "Config created: $configPath"
}

# The folder holds the API key and the scripts the agent runs: only SYSTEM and Administrators may access it.
& icacls.exe $InstallDir /inheritance:r /grant:r '*S-1-5-18:(OI)(CI)F' '*S-1-5-32-544:(OI)(CI)F' | Out-Null

$exe = Join-Path $InstallDir $ExeName
$action    = New-ScheduledTaskAction -Execute $exe -Argument ('-config "{0}"' -f $configPath) -WorkingDirectory $InstallDir
$trigger   = New-ScheduledTaskTrigger -AtStartup
$principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
$settings  = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable `
    -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
Register-ScheduledTask -TaskName $TaskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
    -Description 'Kelops metrics agent (system and custom metrics)' -Force | Out-Null
Start-ScheduledTask -TaskName $TaskName

Start-Sleep -Seconds 2
$version = (& $exe --version)
Write-Host "$version is installed. Task state: $((Get-ScheduledTask -TaskName $TaskName).State)"
Write-Host "  folder:     $InstallDir"
Write-Host "  log:        $(Join-Path $InstallDir 'agent.log')"
Write-Host "  preview:    & `"$exe`" --dry-run"
Write-Host "  own checks: put scripts (.ps1, .bat, .cmd, .exe) into $(Join-Path $InstallDir 'checks.d')"
