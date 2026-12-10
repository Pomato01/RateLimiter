param(
    [int[]]$Vus = @(10, 100, 500),
    [string[]]$Algos = @("fixed", "sliding", "token"),
    [string[]]$Scenarios = @("allow", "deny"),
    [int]$Duration = 15
)
$ErrorActionPreference = "Stop"
Set-Location (Split-Path $PSScriptRoot -Parent)
New-Item -ItemType Directory -Force results\raw, bin | Out-Null

go build -o bin\server.exe .\cmd\server
if ($LASTEXITCODE -ne 0) { throw "build failed" }

$csv = "results\bench.csv"
Remove-Item $csv -ErrorAction SilentlyContinue

foreach ($scn in $Scenarios) {
  foreach ($algo in $Algos) {
    foreach ($v in $Vus) {
      Write-Host "=== $algo / $scn / $v clients ===" -ForegroundColor Cyan
      docker compose exec -T redis redis-cli FLUSHALL | Out-Null

      $env:ALGO = $algo
      $env:WINDOW_SEC = "10"
      $env:FAIL_MODE = "closed"
      $env:POOL_SIZE = "600"
      $env:BENCH_LIMIT = if ($scn -eq "allow") { "1000000000" } else { "1" }

      $proc = Start-Process -FilePath ".\bin\server.exe" -PassThru -WindowStyle Hidden `
        -RedirectStandardOutput "results\server.log" -RedirectStandardError "results\server.err.log"
      try {
        $ready = $false
        for ($i = 0; $i -lt 50 -and -not $ready; $i++) {
          try { Invoke-RestMethod http://127.0.0.1:8080/healthz | Out-Null; $ready = $true }
          catch { Start-Sleep -Milliseconds 100 }
        }
        if (-not $ready) { throw "server did not start; see results\server.err.log" }

        $raw = "results\raw\$algo-$scn-$v.json"
        k6 run --quiet -e VUS=$v -e DURATION="${Duration}s" -e SCENARIO=$scn -e OUT=$raw bench\load.js
        if ($LASTEXITCODE -ne 0) { throw "k6 failed" }

        $r = Get-Content $raw | ConvertFrom-Json
        $m = Invoke-RestMethod http://127.0.0.1:8080/metrics
        $serverTotal = $m.allowed + $m.denied + $m.errors
        if ($serverTotal -ne $r.reqs) {
          Write-Warning "k6 counted $($r.reqs) requests but the server counted $serverTotal"
        }

        [pscustomobject]@{
          algo         = $algo
          scenario     = $scn
          clients      = $v
          requests     = $r.reqs
          req_per_sec  = [math]::Round($r.rps)
          avg_ms       = [math]::Round($r.avg, 2)
          p95_ms       = [math]::Round($r.p95, 2)
          p99_ms       = [math]::Round($r.p99, 2)
          max_ms       = [math]::Round($r.max, 1)
          http_200     = $r.c200
          http_429     = $r.c429
          other        = $r.other
          server_total = $serverTotal
        } | Export-Csv $csv -Append -NoTypeInformation
      }
      finally {
        Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        Start-Sleep -Seconds 1
      }
    }
  }
}

Remove-Item Env:ALGO, Env:WINDOW_SEC, Env:FAIL_MODE, Env:POOL_SIZE, Env:BENCH_LIMIT -ErrorAction SilentlyContinue

# README-ready table
$md = @(
  "| Scenario | Algorithm | Clients | Req/s | p99 (ms) | 200 | 429 | Errors |",
  "|---|---|---:|---:|---:|---:|---:|---:|"
)
foreach ($row in (Import-Csv $csv)) {
  $md += "| $($row.scenario) | $($row.algo) | $($row.clients) | $($row.req_per_sec) | $($row.p99_ms) | $($row.http_200) | $($row.http_429) | $($row.other) |"
}
$md | Set-Content results\bench.md
Write-Host "`nWrote results\bench.csv and results\bench.md" -ForegroundColor Green