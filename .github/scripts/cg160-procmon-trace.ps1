param(
  [Parameter(Mandatory = $true)]
  [ValidateSet('Preflight', 'FullContext')]
  [string]$Mode
)

$ErrorActionPreference = 'Stop'
$procmon = Join-Path $env:RUNNER_TEMP 'cg160-procmon\Procmon64.exe'

function Assert-Admin {
  $principal = [Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()
  if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    throw 'Procmon capture preflight requires an elevated Windows runner.'
  }
}

function Start-Trace([string]$pml) {
  if (Get-Process Procmon64 -ErrorAction SilentlyContinue) {
    throw 'Procmon64 is already running; refusing to attach to an unowned capture.'
  }
  $watcher = [System.IO.FileSystemWatcher]::new((Split-Path -LiteralPath $pml -Parent), (Split-Path -LiteralPath $pml -Leaf))
  $watcher.EnableRaisingEvents = $true
  $p = $null
  try {
    $p = Start-Process -FilePath $procmon -ArgumentList @('/AcceptEula', '/Quiet', '/Minimized', '/BackingFile', $pml) -WorkingDirectory (Get-Location) -PassThru -WindowStyle Hidden
    $deadline = [DateTime]::UtcNow.AddSeconds(30)
    while ([DateTime]::UtcNow -lt $deadline) {
      if (Test-Path -LiteralPath $pml) {
        $file = Get-Item -LiteralPath $pml
        if ($file.Length -gt 0) { return $p }
      }
      if (-not (Get-Process -Id $p.Id -ErrorAction SilentlyContinue)) {
        throw "Procmon exited before capture became ready (pid $($p.Id))."
      }
      $remaining = [int][Math]::Max(1, ($deadline - [DateTime]::UtcNow).TotalMilliseconds)
      [void]$watcher.WaitForChanged([System.IO.WatcherChangeTypes]::All, [Math]::Min(1000, $remaining))
    }
    throw 'Procmon backing file did not become ready within 30 seconds.'
  } catch {
    if ($p -and (Get-Process -Id $p.Id -ErrorAction SilentlyContinue)) {
      try { Stop-Trace $p } catch { }
    }
    throw
  } finally {
    $watcher.Dispose()
  }
}

function Stop-Trace($p) {
  if (-not $p) { return }
  if (-not (Get-Process -Id $p.Id -ErrorAction SilentlyContinue)) {
    throw "Owned Procmon process $($p.Id) exited before capture shutdown."
  }
  $stopError = $null
  try {
    & $procmon /Terminate *> (Join-Path $env:RUNNER_TEMP 'cg160-procmon-terminate.log')
    if ($LASTEXITCODE -ne 0) { $stopError = "Procmon /Terminate exited with code $LASTEXITCODE." }
  } catch {
    $stopError = $_.Exception.Message
  } finally {
    Wait-Process -Id $p.Id -Timeout 30 -ErrorAction SilentlyContinue
    if (Get-Process -Id $p.Id -ErrorAction SilentlyContinue) { Stop-Process -Id $p.Id }
  }
  if ($stopError) { throw $stopError }
}

function Export-Trace([string]$pml, [string]$csv, [switch]$NoImport) {
  if (-not (Test-Path -LiteralPath $pml)) { throw "Missing Procmon trace: $pml" }
  $export = Start-Process -FilePath $procmon -ArgumentList @('/OpenLog', $pml, '/SaveAs', $csv) -PassThru -WindowStyle Hidden
  Wait-Process -Id $export.Id -Timeout 600 -ErrorAction SilentlyContinue
  if (Get-Process -Id $export.Id -ErrorAction SilentlyContinue) {
    Stop-Process -Id $export.Id
    throw "Procmon export process $($export.Id) timed out after 10 minutes."
  }
  $export.Refresh()
  if ($export.ExitCode -ne 0) { throw "Procmon export exited with code $($export.ExitCode)." }
  if (-not (Test-Path -LiteralPath $csv) -or (Get-Item -LiteralPath $csv).Length -eq 0) {
    throw "Procmon did not export a CSV from $pml."
  }
  if (-not $NoImport) { return @(Import-Csv -LiteralPath $csv) }
}

function Assert-ProcmonCsv($events, [string]$path, [string]$label) {
  if ($events.Count -eq 0) { throw "$label CSV has no events." }
  $columns = @($events[0].PSObject.Properties.Name)
  foreach ($required in @('Time of Day', 'Process Name', 'PID', 'Operation', 'Path', 'Result', 'Detail')) {
    if ($columns -notcontains $required) { throw "$label CSV is missing column '$required': $($columns -join ', ')" }
  }
  $create = @($events | Where-Object { $_.Operation -eq 'CreateFile' -and $_.Path -eq $path })
  if (-not ($create | Where-Object { $_.Result -eq 'SUCCESS' })) { throw "$label CSV lacks a successful CreateFile control for $path." }
  if (-not ($create | Where-Object { $_.Result -eq 'SHARING VIOLATION' })) { throw "$label CSV lacks a denied CreateFile control for $path." }
  if (-not ($create | Where-Object { $_.Detail -match 'Desired Access' -and $_.Detail -match 'Share' -and $_.Detail -match 'Disposition' -and $_.Detail -match 'Options' })) {
    throw "$label CSV does not expose CreateFile access, share, disposition, and options details."
  }
  return $create
}

Assert-Admin
$sig = Get-AuthenticodeSignature -FilePath $procmon
if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'CN=Microsoft Corporation' -or $sig.SignerCertificate.Thumbprint -ne 'AB172913A2960A224809EE8A0C371CD47A079B72') {
  throw "Procmon Authenticode verification failed: $($sig.Status), $($sig.SignerCertificate.Subject)"
}
@(
  "mode=$Mode"
  "captured_at_utc=$([DateTime]::UtcNow.ToString('o'))"
  "procmon_path=$procmon"
  "procmon_sha256=$((Get-FileHash -LiteralPath $procmon -Algorithm SHA256).Hash)"
  "procmon_signature=$($sig.Status)"
  "procmon_signer=$($sig.SignerCertificate.Subject)"
  "procmon_thumbprint=$($sig.SignerCertificate.Thumbprint)"
  'procmon_stack_support=Microsoft documents full thread stacks for each operation; raw PML retained'
  'procmon_docs=https://learn.microsoft.com/en-us/sysinternals/downloads/procmon'
) | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')

if ($Mode -eq 'Preflight') {
  $pml = Join-Path $env:RUNNER_TEMP 'cg160-procmon-preflight.pml'
  $csv = Join-Path $env:RUNNER_TEMP 'cg160-procmon-preflight.csv'
  $log = Join-Path $env:RUNNER_TEMP 'cg160-open-preflight.log'
  $controlErrorLog = Join-Path $env:RUNNER_TEMP 'cg160-open-preflight-stderr.txt'
  $trace = $null
  $control = $null
  $preflightError = $null
  try {
    $trace = Start-Trace $pml
    $env:CG160_REPRO_DIR = $env:RUNNER_TEMP
    $control = Start-Process -FilePath (Join-Path (Get-Location) 'cg160-open-repro.exe') -WorkingDirectory (Get-Location) -RedirectStandardOutput $log -RedirectStandardError $controlErrorLog -NoNewWindow -PassThru
    if (-not $control.WaitForExit(120 * 1000)) {
      & taskkill.exe /PID $control.Id /T /F *> $controlErrorLog
      $preflightError = 'Standalone positive/negative controls exceeded their 120-second bound.'
    } elseif ($control.ExitCode -ne 0) {
      Get-Content -LiteralPath $log
      Get-Content -LiteralPath $controlErrorLog
      $preflightError = "Standalone positive/negative controls failed with exit $($control.ExitCode)."
    }
  } catch {
    $preflightError = $_.Exception.Message
  } finally {
    if ($control) {
      $control.Refresh()
      if (-not $control.HasExited) { & taskkill.exe /PID $control.Id /T /F *> $controlErrorLog }
    }
    if ($trace) {
      try { Stop-Trace $trace } catch { if (-not $preflightError) { $preflightError = $_.Exception.Message } }
    }
  }
  $events = $null
  if (Test-Path -LiteralPath $pml) {
    try { $events = Export-Trace $pml $csv } catch { if (-not $preflightError) { $preflightError = $_.Exception.Message } }
  }
  if (-not $events) {
    if ($preflightError) { throw $preflightError }
    throw 'Procmon preflight produced no exported events.'
  }
  $line = Get-Content -LiteralPath $log | Where-Object { $_ -like 'parent pid=* path=*' } | Select-Object -First 1
  if (-not $line -or $line -notmatch 'path="([^"]+)"') {
    if ($preflightError) { throw $preflightError }
    throw 'Standalone control did not report its target path.'
  }
  $path = $Matches[1].Replace('\\', '\')
  try {
    $filtered = Assert-ProcmonCsv $events $path 'Preflight'
    $filtered | Export-Csv -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-preflight-filtered.csv') -NoTypeInformation
  } catch {
    if (-not $preflightError) { $preflightError = $_.Exception.Message }
  }
  "preflight_trace_bytes=$((Get-Item -LiteralPath $pml).Length)" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')
  if ($filtered) { "preflight_event_count=$($filtered.Count)" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt') }
  "preflight_csv_columns=$(@($events[0].PSObject.Properties.Name) -join ',')" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')
  "preflight_csv_has_tid=$(@($events[0].PSObject.Properties.Name) -contains 'TID')" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')
  if ($preflightError) { throw $preflightError }
  exit 0
}

$pml = Join-Path $env:RUNNER_TEMP 'cg160-procmon-full-context.pml'
$csv = Join-Path $env:RUNNER_TEMP 'cg160-procmon-full-context.csv'
$json = Join-Path (Get-Location) 'go-test-windows.json'
$stderr = Join-Path (Get-Location) 'go-test-windows-stderr.txt'
$trace = $null
$test = $null
$testExit = 1
$runError = $null
try {
  $trace = Start-Trace $pml
  $go = (Get-Command go.exe).Source
  $test = Start-Process -FilePath $go -ArgumentList @('test', '-json', '-timeout', '30m', './internal/store', './...') -WorkingDirectory (Get-Location) -RedirectStandardOutput $json -RedirectStandardError $stderr -NoNewWindow -PassThru
  if (-not $test.WaitForExit(65 * 60 * 1000)) { throw 'Full-context Go test exceeded its 65-minute diagnostic bound.' }
  $testExit = $test.ExitCode
} catch {
  $runError = $_.Exception.Message
} finally {
  if ($trace) {
    try { Stop-Trace $trace } catch { if (-not $runError) { $runError = $_.Exception.Message } }
  }
  if ($test) {
    $test.Refresh()
    if (-not $test.HasExited) {
      & taskkill.exe /PID $test.Id /T /F *> $stderr
    }
  }
}

if (Test-Path -LiteralPath $pml) {
  try {
    Export-Trace $pml $csv -NoImport
    $paths = [System.Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
    foreach ($line in [System.IO.File]::ReadLines($json)) {
      if ($line -notmatch '"Output".*CG160') { continue }
      try { $item = ConvertFrom-Json -InputObject $line -ErrorAction Stop } catch { continue }
      if ($item.Output -match 'absolute="([^"]+[.]codegraphignore)"') {
        [void]$paths.Add($Matches[1].Replace('\\', '\'))
      }
    }
    if ($paths.Count -eq 0) { throw 'Go JSON log contains no CG160 .codegraphignore target path.' }
    $targetSummary = [pscustomobject]@{ Count = 0; CreateSucceeded = $false; CreateDenied = $false }
    Import-Csv -LiteralPath $csv | Where-Object { $paths.Contains([string]$_.Path) } | ForEach-Object {
      $targetSummary.Count++
      if ($_.Operation -eq 'CreateFile' -and $_.Result -eq 'SUCCESS') { $targetSummary.CreateSucceeded = $true }
      if ($_.Operation -eq 'CreateFile' -and $_.Result -eq 'SHARING VIOLATION') { $targetSummary.CreateDenied = $true }
      $_
    } | Export-Csv -LiteralPath (Join-Path (Get-Location) 'cg160-procmon-target-events.csv') -NoTypeInformation
    if ($targetSummary.Count -eq 0) { throw 'Procmon export contains no operations on the target paths.' }
    if (-not $targetSummary.CreateSucceeded) { throw 'Target export contains no successful CreateFile operation.' }
    if (-not $targetSummary.CreateDenied) { throw 'Target export contains no denied CreateFile operation.' }
    "full_context_trace_bytes=$((Get-Item -LiteralPath $pml).Length)" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')
    "full_context_target_paths=$($paths -join ';')" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')
    "full_context_target_event_count=$($targetSummary.Count)" | Add-Content -LiteralPath (Join-Path $env:RUNNER_TEMP 'cg160-procmon-receipt.txt')
  } catch {
    if (-not $runError) { $runError = $_.Exception.Message }
  }
}
if (Test-Path -LiteralPath $json) { python .github/scripts/go-test-summary.py $json }
if ($runError) { throw $runError }
exit $testExit
