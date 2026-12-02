<#
.SYNOPSIS
Set up an op node on this Windows machine from the op.exe you copied here: install it, start it at
boot, join the tailnet, and say what to run on the chief. Windows PowerShell 5 or later. The repo is not needed.
.PARAMETER Op
The op.exe to install. Default: op.exe beside this script.
.PARAMETER Name
The node's name on the tailnet (device op-<name>). Default: this machine's short host name.
.PARAMETER KeyStdin
Read a tailnet auth key, one line, from stdin. No key is ever an argument.
#>
[CmdletBinding()]
param(
    [string]$Op = (Join-Path $PSScriptRoot 'op.exe'),
    [string]$Name = '',
    [switch]$KeyStdin
)
$ErrorActionPreference = 'Stop'

function Stop-Step([string]$What) {
    Write-Error "node-setup: $What"
    exit 1
}

if (-not (Test-Path -LiteralPath $Op -PathType Leaf)) { Stop-Step "no op binary at $Op; pass -Op <path>" }

$binDir = Join-Path $env:USERPROFILE '.op\bin'
$opExe = Join-Path $binDir 'op.exe'
New-Item -ItemType Directory -Force -Path $binDir | Out-Null
if ((Resolve-Path -LiteralPath $Op).Path -ne $opExe) { Copy-Item -LiteralPath $Op -Destination $opExe -Force }

$taskName = 'op-node'
$taskArgs = 'node up --foreground'
$elevated = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
if ($elevated) {
    $user = [Security.Principal.WindowsIdentity]::GetCurrent().Name
    $action = New-ScheduledTaskAction -Execute $opExe -Argument ($taskArgs + ' --service') -WorkingDirectory (Join-Path $env:USERPROFILE '.op')
    $trigger = New-ScheduledTaskTrigger -AtStartup
    $principal = New-ScheduledTaskPrincipal -UserId $user -LogonType S4U
    $settings = New-ScheduledTaskSettingsSet -ExecutionTimeLimit ([TimeSpan]::Zero) -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -MultipleInstances IgnoreNew -RestartCount 999 -RestartInterval (New-TimeSpan -Minutes 1)
    Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
    Start-ScheduledTask -TaskName $taskName
    Write-Output "starts at boot: scheduled task $taskName"
} else {
    $runKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
    New-ItemProperty -Path $runKey -Name $taskName -Value ('"' + $opExe + '" ' + $taskArgs) -PropertyType String -Force | Out-Null
    Write-Output "this session is not elevated: starts at logon, not at boot, through HKCU Run entry $taskName; run this script elevated for a scheduled task"
}

# Start the node now: the task when there is one, else op node up in the background.
if (-not $elevated) {
    & $opExe node up
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
} else {
    $nodeJson = Join-Path $env:USERPROFILE ".op\node\node.json"
    for ($i = 0; $i -lt 300 -and -not (Test-Path -LiteralPath $nodeJson); $i++) { Start-Sleep -Milliseconds 100 }
    if (-not (Test-Path -LiteralPath $nodeJson)) { Stop-Step "the node did not start within 30s; run: Start-ScheduledTask op-node" }
}

$joinArgs = @('node', 'join')
if ($Name -ne '') { $joinArgs += @('--name', $Name) }
if ($KeyStdin) { $joinArgs += '--key-stdin' }
if ($KeyStdin) { $out = @($input | & $opExe @joinArgs) } else { $out = @(& $opExe @joinArgs) }
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
$out | ForEach-Object { Write-Output $_ }

if ($Name -eq '') {
    foreach ($line in $out) {
        if ($line -match 'joined as op-([a-z0-9-]+)') { $Name = $Matches[1]; break }
    }
}
if ($Name -eq '') { Stop-Step "joined, but the node's name was not in op's answer; run: op node join" }
Write-Output "on the chief: op node add $Name"
