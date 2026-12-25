# Shared helpers for driving the Windows acceptance VM over PowerShell Direct.
# Every function assumes it runs on the host with Hyper-V access (elevated).

$global:GuestLibRoot = $PSScriptRoot

# Entry scripts dot-source this file first, then call Assert-Elevated once so
# the whole flow runs through the workspace's reusable elevation broker.
function Assert-Elevated {
    param(
        [Parameter(Mandatory)][string]$ScriptPath,
        [System.Collections.IDictionary]$Parameters = @{},
        [switch]$Skip
    )
    if ($Skip) { return }
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        return
    }

    $sourceRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..\..\..')).Path
    $client = Join-Path $sourceRoot 'scripts\elevated_runner.py'
    if (-not (Test-Path -LiteralPath $client)) {
        throw "elevation broker client not found: $client"
    }
    $python = Get-Command python -ErrorAction SilentlyContinue
    if (-not $python) { throw 'python is required to call the elevation broker' }
    $parameterMap = @{}
    foreach ($key in $Parameters.Keys) {
        $value = $Parameters[$key]
        if ($value -is [System.Management.Automation.SwitchParameter]) {
            $parameterMap[$key] = [bool]$value
            continue
        }
        $parameterMap[$key] = [string]$value
    }
    $leaf = Split-Path -Leaf $ScriptPath
    $workflow = if ($leaf -in @('New-VMCheckpoint.ps1', 'Restore-VMCheckpoint.ps1')) {
        'hyperv-checkpoint-manage'
    } else {
        'hyperv-vm-acceptance'
    }
    $payload = @{ script = $leaf; parameters = $parameterMap } |
        ConvertTo-Json -Depth 6 -Compress
    & $python.Source $client --workflow $workflow --source $sourceRoot --payload-json $payload
    exit $LASTEXITCODE
}

function Get-GuestCredential {
    param(
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant'
    )
    $secure = ConvertTo-SecureString $Password -AsPlainText -Force
    New-Object System.Management.Automation.PSCredential($User, $secure)
}

function New-GuestSession {
    param(
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant'
    )
    New-PSSession -VMName $VMName -Credential (Get-GuestCredential -User $User -Password $Password)
}

function Wait-GuestReady {
    param(
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant',
        [int]$TimeoutSec = 900
    )
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    while ($true) {
        try {
            $s = New-GuestSession -VMName $VMName -User $User -Password $Password
            $boot = Invoke-Command -Session $s {
                (Get-CimInstance Win32_OperatingSystem).LastBootUpTime
            }
            Remove-PSSession $s
            return $boot
        } catch {
            if ((Get-Date) -gt $deadline) {
                throw "guest $VMName did not accept PowerShell Direct within $TimeoutSec s: $($_.Exception.Message)"
            }
            Start-Sleep -Seconds 5
        }
    }
}

# The guest-side runner is an interactive scheduled task. After a checkpoint
# restore the autologon session may not exist yet, so a task triggered too early
# stays queued until the timeout. Wait for explorer in the console session.
function Wait-GuestInteractive {
    param(
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant',
        [int]$TimeoutSec = 300
    )
    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    while ($true) {
        try {
            $s = New-GuestSession -VMName $VMName -User $User -Password $Password
            $ready = Invoke-Command -Session $s {
                [bool](Get-Process explorer -ErrorAction SilentlyContinue |
                    Where-Object { $_.SessionId -ne 0 })
            }
            Remove-PSSession $s
            if ($ready) { return }
        } catch {
            # Not reachable yet.
        }
        if ((Get-Date) -gt $deadline) {
            throw "no interactive guest session within $TimeoutSec s"
        }
        Start-Sleep -Seconds 3
    }
}

function Restart-GuestAndWait {
    param(
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant',
        [int]$TimeoutSec = 900
    )
    $s = New-GuestSession -VMName $VMName -User $User -Password $Password
    $before = Invoke-Command -Session $s {
        (Get-CimInstance Win32_OperatingSystem).LastBootUpTime
    }
    try {
        Invoke-Command -Session $s { Restart-Computer -Force } -ErrorAction SilentlyContinue
    } catch {
        # The session dies with the reboot; that is expected.
    }
    Remove-PSSession $s -ErrorAction SilentlyContinue
    Start-Sleep -Seconds 10

    $deadline = (Get-Date).AddSeconds($TimeoutSec)
    while ($true) {
        try {
            $t = New-GuestSession -VMName $VMName -User $User -Password $Password
            $after = Invoke-Command -Session $t {
                (Get-CimInstance Win32_OperatingSystem).LastBootUpTime
            }
            Remove-PSSession $t
            if ($after -gt $before) { return $after }
        } catch {
            # Not back yet.
        }
        if ((Get-Date) -gt $deadline) {
            throw "guest $VMName did not report a new boot within $TimeoutSec s"
        }
        Start-Sleep -Seconds 5
    }
}

function Initialize-GuestRunner {
    param([System.Management.Automation.Runspaces.PSSession]$Session)

    Invoke-Command -Session $Session -ScriptBlock {
        New-Item -ItemType Directory -Force -Path 'C:\flashcli-test' | Out-Null
        if (-not (Get-ScheduledTask -TaskName 'FlashcliGuestTask' -ErrorAction SilentlyContinue)) {
            $action = New-ScheduledTaskAction -Execute 'powershell.exe' `
                -Argument '-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File "C:\flashcli-test\task-run.ps1"'
            $principal = New-ScheduledTaskPrincipal -UserId "$env:COMPUTERNAME\vagrant" `
                -LogonType Interactive -RunLevel Highest
            $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries `
                -DontStopIfGoingOnBatteries -MultipleInstances IgnoreNew `
                -ExecutionTimeLimit (New-TimeSpan -Hours 4)
            Register-ScheduledTask -TaskName 'FlashcliGuestTask' -Action $action `
                -Principal $principal -Settings $settings -Force | Out-Null
        }
    } | Out-Null
}

function Copy-GuestPayloadOnce {
    param(
        [Parameter(Mandatory)][string]$SetupExe,
        [string]$PayloadDir = '',
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant'
    )
    $s = New-GuestSession -VMName $VMName -User $User -Password $Password
    try {
        Invoke-Command -Session $s -ScriptBlock {
            New-Item -ItemType Directory -Force -Path 'C:\flashcli-test\payload' | Out-Null
        } | Out-Null
        Copy-Item -ToSession $s -LiteralPath $SetupExe `
            -Destination 'C:\flashcli-test\setup.exe' -Force
        if ($PayloadDir) {
            Copy-Item -ToSession $s -Path (Join-Path $PayloadDir '*') `
                -Destination 'C:\flashcli-test\payload' -Force
        }
    } finally {
        Remove-PSSession $s
    }
}

function Copy-GuestPayload {
    param(
        [Parameter(Mandatory)][string]$SetupExe,
        [string]$PayloadDir = '',
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant'
    )
    for ($attempt = 1; $attempt -le 3; $attempt++) {
        try {
            return Copy-GuestPayloadOnce -SetupExe $SetupExe -PayloadDir $PayloadDir `
                -VMName $VMName -User $User -Password $Password
        } catch {
            $message = $_.Exception.Message
            if ($attempt -lt 3 -and $message -match 'Broken|not open|WinRM|session|deserializ') {
                "guest copy failed ($message); retrying in 10 s (attempt $attempt/3)"
                Start-Sleep -Seconds 10
                continue
            }
            throw
        }
    }
}

# Runs a guest-side script through the interactive scheduled task (the setup
# binary refuses to run from a PowerShell Direct session: it needs the
# interactive shell that owns the logon session) and returns its log + exit.
function Invoke-GuestScriptOnce {
    param(
        [Parameter(Mandatory)][string]$Script,
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant',
        [int]$TimeoutSec = 3600
    )
    $s = New-GuestSession -VMName $VMName -User $User -Password $Password
    try {
        Wait-GuestInteractive -VMName $VMName -User $User -Password $Password
        Initialize-GuestRunner -Session $s
        Copy-Item -ToSession $s -LiteralPath (Join-Path $global:GuestLibRoot 'guest-task-run.ps1') `
            -Destination 'C:\flashcli-test\task-run.ps1' -Force
        Copy-Item -ToSession $s -LiteralPath $Script `
            -Destination 'C:\flashcli-test\task-job.ps1' -Force

        Invoke-Command -Session $s -ScriptBlock {
            Stop-ScheduledTask -TaskName 'FlashcliGuestTask' -ErrorAction SilentlyContinue
            Remove-Item -LiteralPath 'C:\flashcli-test\task.exit', 'C:\flashcli-test\task.log' `
                -Force -ErrorAction SilentlyContinue
            & schtasks.exe /run /tn FlashcliGuestTask | Out-Null
        }

        $deadline = (Get-Date).AddSeconds($TimeoutSec)
        while (-not (Invoke-Command -Session $s { Test-Path 'C:\flashcli-test\task.exit' })) {
            if ((Get-Date) -gt $deadline) {
                Invoke-Command -Session $s {
                    Stop-ScheduledTask -TaskName 'FlashcliGuestTask' -ErrorAction SilentlyContinue
                } | Out-Null
                throw "guest script did not finish within $TimeoutSec s"
            }
            Start-Sleep -Seconds 2
        }

        Invoke-Command -Session $s -ScriptBlock {
            [pscustomobject]@{
                Exit = [int](Get-Content -LiteralPath 'C:\flashcli-test\task.exit' -Raw)
                Log  = (Get-Content -LiteralPath 'C:\flashcli-test\task.log' -Raw -ErrorAction SilentlyContinue)
            }
        }
    } finally {
        Remove-PSSession $s
    }
}

# A guest reboot or WinRM service restart can break an open PowerShell Direct
# session. Recreate the session and re-run the phase; checkpoints make it safe.
function Invoke-GuestScript {
    param(
        [Parameter(Mandatory)][string]$Script,
        [string]$VMName = 'FLASHTEST-W11',
        [string]$User = 'vagrant',
        [string]$Password = 'vagrant',
        [int]$TimeoutSec = 3600
    )
    $attempts = 3
    for ($attempt = 1; $attempt -le $attempts; $attempt++) {
        try {
            return Invoke-GuestScriptOnce -Script $Script -VMName $VMName -User $User `
                -Password $Password -TimeoutSec $TimeoutSec
        } catch {
            $message = $_.Exception.Message
            if ($attempt -lt $attempts -and
                $message -match 'Broken|not open|WinRM|session|deserializ') {
                "guest session lost ($message); retrying in 15 s (attempt $attempt/$attempts)"
                Start-Sleep -Seconds 15
                continue
            }
            throw
        }
    }
}

