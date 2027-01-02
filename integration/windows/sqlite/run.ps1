#Requires -RunAsAdministrator
# Run on a disposable Windows host with the verified osquery zip extracted.
param([Parameter(Mandatory)][string]$OsqueryDir)
$ErrorActionPreference = 'Stop'
$PSNativeCommandUseErrorActionPreference = $true
if (Get-Service osqueryd -ErrorAction SilentlyContinue) { throw 'osqueryd is already installed' }
$id = "GorillaSQLite-$([guid]::NewGuid())"
$root = Join-Path $env:ProgramFiles $id
$writer = "$root\writer.exe"
$daemon = "$root\osqueryd.exe"
$config = "$root\osquery.conf"
$log = "$root\osqueryd.snapshots.log"

function Invoke-Writer($mode, $stage) {
    $action = New-ScheduledTaskAction -Execute $writer -Argument "-test.run=^TestServiceWriter$ -journal=$mode -writer-phase=$stage"
    Register-ScheduledTask -TaskName $id -Action $action -User SYSTEM | Out-Null
    try {
        Start-ScheduledTask -TaskName $id
        foreach ($i in 1..30) {
            Start-Sleep 1
            $task = Get-ScheduledTaskInfo -TaskName $id
            if ($task.LastRunTime.Year -gt 2000 -and (Get-ScheduledTask -TaskName $id).State -eq 'Ready') {
                if ($task.LastTaskResult) { throw "Writer $stage exited $($task.LastTaskResult)" }
                return
            }
        }
        Stop-ScheduledTask -TaskName $id
        throw "Writer timed out during $stage"
    } finally {
        Unregister-ScheduledTask -TaskName $id -Confirm:$false
    }
}

function Wait-Snapshot($stage) {
    foreach ($i in 1..45) {
        Start-Sleep 1
        if ((Get-Service osqueryd).Status -ne 'Running') { throw 'osqueryd stopped unexpectedly' }
        if (Test-Path $log) {
            $entry = Get-Content $log -Tail 1 | ConvertFrom-Json
            if ($entry.snapshot.stage -eq $stage) {
                Write-Host "Scheduled query observed $stage"
                return
            }
        }
    }
    Get-Content "$root\*.log" -Tail 5
    throw "No scheduled snapshot for $stage"
}

function Test-ServiceReader($mode) {
    $db = "$root\history-$mode.db"
    @{
        auto_table_construction = @{ gorilla_items = @{
            path = $db
            columns = @('item','outcome','target')
            query = 'SELECT item,outcome,target FROM gorilla_items'
        }}
        schedule = @{ probe = @{
            query = "SELECT CASE WHEN count(*)=0 THEN 'missing' WHEN count(*)=1 AND min(item)='Browser' THEN min(outcome) ELSE 'invalid' END AS stage FROM gorilla_items"
            interval = 2
            snapshot = $true
        }}
    } | ConvertTo-Json -Depth 5 | Set-Content $config -Encoding utf8NoBOM
    $cmd = '"{0}" --config_path="{1}" --logger_path="{2}" --database_path="{2}\state-{3}" --pidfile="{2}\daemon.pid" --disable_watchdog --disable_extensions --disable_events --logger_snapshot_event_type=false' -f $daemon,$config,$root,$mode
    New-Service osqueryd -BinaryPathName $cmd -StartupType Manual | Out-Null
    try {
        Start-Service osqueryd
        Wait-Snapshot missing
        Invoke-Writer $mode initial
        Wait-Snapshot initial
        Invoke-Writer $mode migrated
        Wait-Snapshot migrated
        Remove-Item $db
        Wait-Snapshot missing
        Invoke-Writer $mode recreated
        Wait-Snapshot recreated
        Stop-Service osqueryd
        Remove-Item $log
        Start-Service osqueryd
        Wait-Snapshot recreated
    } finally {
        Stop-Service osqueryd
        Remove-Service osqueryd
    }
}

function Measure-Query($db, $table, $sql, $expected) {
    @{ auto_table_construction = @{ probe = @{
        path = $db.FullName
        columns = @('item','outcome','target')
        query = "SELECT item,outcome,target FROM $table"
    }}} | ConvertTo-Json -Depth 4 | Set-Content $config -Encoding utf8NoBOM
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $proc = Start-Process $env:GORILLA_OSQUERYI -ArgumentList "--config_path=`"$config`" --json `"$sql`"" -RedirectStandardOutput "$root\rows.json" -NoNewWindow -PassThru
    $peak = 0
    while (!$proc.WaitForExit(10)) {
        if ($timer.Elapsed.TotalSeconds -gt 90) {
            $proc.Kill()
            throw "osqueryi timed out on $db"
        }
        try {
            $proc.Refresh()
            $peak = [Math]::Max([long]$peak, $proc.PeakWorkingSet64)
        } catch {
            if (!$proc.HasExited) { throw }
        }
    }
    $proc.WaitForExit()
    $timer.Stop()
    $rows = Get-Content "$root\rows.json" -Raw | ConvertFrom-Json
    if ($proc.ExitCode -ne 0 -or $rows.n -ne "$expected" -or !$peak) { throw "Invalid measurement for $table on $db" }
    Write-Host "$($db.BaseName) closedDB=$($db.Length)B $table rows=$expected osqueryi=$($timer.ElapsedMilliseconds)ms sampledPeak=$([Math]::Round($peak/1MB,1))MiB"
}

New-Item $root -ItemType Directory | Out-Null
try {
    $env:GORILLA_OSQUERYI = "$OsqueryDir\osqueryi.exe"
    $env:GORILLA_SQLITE_SCALE = $root
    Copy-Item "$OsqueryDir\osqueryd\osqueryd.exe" $daemon
    go test -c -o $writer ./integration/windows/sqlite
    & $writer '-test.v' '-test.timeout=5m'
    foreach ($db in Get-ChildItem $root -Filter '*.db') {
        $items = [int]($db.BaseName.Split('-')[1])
        $runs = if ($items -eq 1000) { 1000 } else { 2160 }
        Measure-Query $db gorilla_items 'SELECT count(*) AS n FROM probe' $items
        # Compare the same question with the outcome filter outside vs inside ATC.
        $query = "SELECT count(*) AS n FROM probe WHERE item='Managed app 0001' AND outcome='failed'"
        $expected = [Math]::Floor($runs/100)
        Measure-Query $db results $query $expected
        Measure-Query $db "results WHERE outcome='failed'" $query $expected
    }
    foreach ($mode in 'delete','wal') {
        Write-Host "Testing osqueryd with $mode"
        Test-ServiceReader $mode
    }
} finally {
    Remove-Item $root -Recurse -Force
}
