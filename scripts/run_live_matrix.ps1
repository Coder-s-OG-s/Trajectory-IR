# Smoke the live integration matrix against docker-compose.live.yml.
# Usage (from repo root):
#   .\scripts\run_live_matrix.ps1
#   .\scripts\run_live_matrix.ps1 -WithTemporal
#   .\scripts\run_live_matrix.ps1 -UpOnly
param(
    [switch]$WithTemporal,
    [switch]$UpOnly,
    [switch]$SkipUp
)

$ErrorActionPreference = "Stop"
$Root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
Set-Location $Root

if (Test-Path ".env") {
    Get-Content ".env" | ForEach-Object {
        $line = $_.Trim()
        if ($line -and -not $line.StartsWith("#") -and $line.Contains("=")) {
            $parts = $line.Split("=", 2)
            $name = $parts[0].Trim()
            $val = $parts[1].Trim()
            if (($val.StartsWith('"') -and $val.EndsWith('"') -and $val.Length -ge 2) -or
                ($val.StartsWith("'") -and $val.EndsWith("'") -and $val.Length -ge 2)) {
                $val = $val.Substring(1, $val.Length - 2)
            }
            if ($name -match '^[a-zA-Z_][a-zA-Z0-9_]*$') {
                if (-not [System.Environment]::GetEnvironmentVariable($name)) {
                    [System.Environment]::SetEnvironmentVariable($name, $val)
                }
            }
        }
    }
}

function Format-UrlEncoded([string]$val) {
    if ([string]::IsNullOrEmpty($val)) { return "" }
    return [System.Uri]::EscapeDataString($val)
}

$postgresUser = if ($env:POSTGRES_USER) { $env:POSTGRES_USER } else { "trajir" }
$postgresPassword = if ($env:POSTGRES_PASSWORD) { $env:POSTGRES_PASSWORD } else { "trajir" }
$postgresDb = if ($env:POSTGRES_DB) { $env:POSTGRES_DB } else { "trajir" }
$minioUser = if ($env:MINIO_ROOT_USER) { $env:MINIO_ROOT_USER } else { "minioadmin" }
$minioPassword = if ($env:MINIO_ROOT_PASSWORD) { $env:MINIO_ROOT_PASSWORD } else { "minioadmin" }

# Scope the compose project to this checkout so two checkouts (even ones with the
# same directory name) never share or recreate each other's containers.
# Override with COMPOSE_PROJECT_NAME (env or .env).
if (-not $env:COMPOSE_PROJECT_NAME) {
    $sha1 = [System.Security.Cryptography.SHA1]::Create()
    $digest = $sha1.ComputeHash([System.Text.Encoding]::UTF8.GetBytes($Root))
    $suffix = ([System.BitConverter]::ToString($digest) -replace '-', '').Substring(0, 10).ToLowerInvariant()
    $env:COMPOSE_PROJECT_NAME = "trajir-live-$suffix"
}

# Host ports published by docker-compose.live.yml (loopback only). Override per
# checkout to run more than one stack at a time.
function Get-HostPort([string]$name, [string]$default) {
    $val = [System.Environment]::GetEnvironmentVariable($name)
    if (-not $val) { $val = $default }
    if ($val -notmatch '^[0-9]{1,5}$' -or [int]$val -lt 1 -or [int]$val -gt 65535) {
        throw "$name must be a TCP port between 1 and 65535, got: $val"
    }
    [System.Environment]::SetEnvironmentVariable($name, $val)
    return $val
}
$postgresHostPort = Get-HostPort "POSTGRES_HOST_PORT" "5432"
$minioApiHostPort = Get-HostPort "MINIO_API_HOST_PORT" "9000"
$null = Get-HostPort "MINIO_CONSOLE_HOST_PORT" "9001"
$temporalHostPort = Get-HostPort "TEMPORAL_HOST_PORT" "7233"

$pythonBin = if ($env:PYTHON) {
    $env:PYTHON
} elseif ($env:PYTHON_BIN) {
    $env:PYTHON_BIN
} elseif (Get-Command python -ErrorAction SilentlyContinue) {
    "python"
} elseif (Get-Command python3 -ErrorAction SilentlyContinue) {
    "python3"
} else {
    $null
}

$encUser = Format-UrlEncoded $postgresUser
$encPassword = Format-UrlEncoded $postgresPassword
$encDb = Format-UrlEncoded $postgresDb

$env:TRAJIR_DATABASE_URL = if ($env:TRAJIR_DATABASE_URL) { $env:TRAJIR_DATABASE_URL } else { "postgresql://${encUser}:${encPassword}@127.0.0.1:${postgresHostPort}/${encDb}" }
$env:TRAJIR_S3_ENDPOINT_URL = if ($env:TRAJIR_S3_ENDPOINT_URL) { $env:TRAJIR_S3_ENDPOINT_URL } else { "http://127.0.0.1:${minioApiHostPort}" }
$env:TRAJIR_S3_BUCKET = if ($env:TRAJIR_S3_BUCKET) { $env:TRAJIR_S3_BUCKET } else { "trajir" }
$env:AWS_ACCESS_KEY_ID = if ($env:AWS_ACCESS_KEY_ID) { $env:AWS_ACCESS_KEY_ID } else { $minioUser }
$env:AWS_SECRET_ACCESS_KEY = if ($env:AWS_SECRET_ACCESS_KEY) { $env:AWS_SECRET_ACCESS_KEY } else { $minioPassword }
$env:AWS_DEFAULT_REGION = if ($env:AWS_DEFAULT_REGION) { $env:AWS_DEFAULT_REGION } else { "us-east-1" }
$env:TEMPORAL_HOSTPORT = if ($env:TEMPORAL_HOSTPORT) { $env:TEMPORAL_HOSTPORT } else { "localhost:${temporalHostPort}" }

function Test-IsLoopback($target) {
    if (-not $target) { return $false }
    return ($target -match '^(?:[a-zA-Z][a-zA-Z0-9+.-]*://)?(?:[^@/]*@)?(127(?:\.[0-9]+){3}|localhost|\[::1\]|::1)(?::[0-9]+)?(?:/.*)?$')
}

if (($postgresPassword -eq "trajir" -or $env:AWS_SECRET_ACCESS_KEY -eq "minioadmin") -and
    (-not (Test-IsLoopback $env:TRAJIR_DATABASE_URL) -or -not (Test-IsLoopback $env:TRAJIR_S3_ENDPOINT_URL))) {
    Write-Warning "Default development credentials detected on non-loopback endpoint."
    Write-Warning "Do not use default credentials on public or untrusted networks."
}

if (-not $SkipUp) {
    Write-Host "==> docker compose up [project: $($env:COMPOSE_PROJECT_NAME)]"
    if ($WithTemporal) {
        docker compose -f docker-compose.live.yml up -d
    } else {
        docker compose -f docker-compose.live.yml up -d postgres minio
    }
    if ($LASTEXITCODE -ne 0) { throw "docker compose up failed" }

    Write-Host "==> wait postgres healthy"
    $ok = $false
    for ($i = 1; $i -le 60; $i++) {
        docker compose -f docker-compose.live.yml exec -T postgres pg_isready -U $postgresUser -d $postgresDb 2>$null | Out-Null
        if ($LASTEXITCODE -eq 0) { $ok = $true; break }
        Start-Sleep -Seconds 2
    }
    if (-not $ok) { throw "postgres not ready" }

    Write-Host "==> wait minio healthy"
    $ok = $false
    $minioLiveUrl = "http://127.0.0.1:${minioApiHostPort}/minio/health/live"
    for ($i = 1; $i -le 60; $i++) {
        try {
            $r = Invoke-WebRequest -Uri $minioLiveUrl -UseBasicParsing -TimeoutSec 2
            if ($r.StatusCode -eq 200) { $ok = $true; break }
        } catch {}
        Start-Sleep -Seconds 2
    }
    if (-not $ok) { throw "minio not ready" }
}

if ($UpOnly) {
    Write-Host "stack is up; exiting (-UpOnly)"
    exit 0
}

Write-Host "==> ensure MinIO bucket exists"
if (-not $pythonBin) {
    throw "neither python3 nor python found on PATH"
}
& $pythonBin -c @"
import os
from trajectory_ir.drivers.s3.cas import build_s3_client_from_env
bucket = os.environ['TRAJIR_S3_BUCKET']
client = build_s3_client_from_env()
try:
    client.head_bucket(Bucket=bucket)
    print('bucket exists:', bucket)
except Exception:
    client.create_bucket(Bucket=bucket)
    print('bucket created:', bucket)
"@
if ($LASTEXITCODE -ne 0) { throw "bucket ensure failed (pip install -e '.[s3]' ?)" }

Write-Host "==> Python live Postgres"
& $pythonBin -m pytest test/integration/test_postgres_live.py -q
if ($LASTEXITCODE -ne 0) { throw "postgres live failed" }

Write-Host "==> Python live MinIO"
& $pythonBin -m pytest test/integration/test_s3_minio_live.py -q
if ($LASTEXITCODE -ne 0) { throw "minio live failed" }

Write-Host "==> Go live Postgres"
Push-Location go
go test ./trajir/postgres/... -count=1
if ($LASTEXITCODE -ne 0) { Pop-Location; throw "go postgres live failed" }
Write-Host "==> Go live S3 CAS"
go test ./trajir/cas -run TestLiveS3StoreFromEnvRoundTrip -count=1
if ($LASTEXITCODE -ne 0) { Pop-Location; throw "go s3 live failed" }
if ($WithTemporal) {
    Write-Host "==> Go Temporal integration"
    go test -tags=temporal_integration ./trajir/durable/temporal -count=1 -v
    if ($LASTEXITCODE -ne 0) { Pop-Location; throw "temporal live failed" }
} else {
    Write-Host "==> skip Temporal (pass -WithTemporal to enable)"
}
Pop-Location

Write-Host "OK: live matrix passed"
