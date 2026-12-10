#!/usr/bin/env bash
# Smoke the live integration matrix against docker-compose.live.yml.
# Usage (from repo root):
#   ./scripts/run_live_matrix.sh
#   ./scripts/run_live_matrix.sh --with-temporal
#   ./scripts/run_live_matrix.sh --up-only
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

WITH_TEMPORAL=0
UP_ONLY=0
SKIP_UP=0
for arg in "$@"; do
  case "$arg" in
    --with-temporal) WITH_TEMPORAL=1 ;;
    --up-only) UP_ONLY=1 ;;
    --skip-up) SKIP_UP=1 ;;
    -h|--help)
      sed -n '1,8p' "$0"
      exit 0
      ;;
    *)
      echo "unknown arg: $arg" >&2
      exit 2
      ;;
  esac
done

if [[ -f .env ]]; then
  while IFS= read -r line || [[ -n "$line" ]]; do
    line="${line#"${line%%[![:space:]]*}"}"
    line="${line%"${line##*[![:space:]]}"}"
    [[ -z "$line" || "$line" == \#* ]] && continue
    if [[ "$line" == *"="* ]]; then
      key="${line%%=*}"
      val="${line#*=}"
      key="${key#"${key%%[![:space:]]*}"}"
      key="${key%"${key##*[![:space:]]}"}"
      val="${val#"${val%%[![:space:]]*}"}"
      val="${val%"${val##*[![:space:]]}"}"
      if [[ ("$val" == \"*\" && "$val" == *\" && ${#val} -ge 2) || ("$val" == \'*\' && "$val" == *\' && ${#val} -ge 2) ]]; then
        val="${val:1}"; val="${val%?}"
      fi
      if [[ "$key" =~ ^[a-zA-Z_][a-zA-Z0-9_]*$ ]]; then
        if [[ -z "${!key+x}" ]]; then
          export "$key"="$val"
        fi
      fi
    fi
  done < .env
fi

POSTGRES_USER="${POSTGRES_USER:-trajir}"
POSTGRES_PASSWORD="${POSTGRES_PASSWORD:-trajir}"
POSTGRES_DB="${POSTGRES_DB:-trajir}"
MINIO_ROOT_USER="${MINIO_ROOT_USER:-minioadmin}"
MINIO_ROOT_PASSWORD="${MINIO_ROOT_PASSWORD:-minioadmin}"

# Scope the compose project to this checkout so two checkouts (even ones with the
# same directory name) never share or recreate each other's containers.
# Override with COMPOSE_PROJECT_NAME (env or .env).
if [[ -z "${COMPOSE_PROJECT_NAME:-}" ]]; then
  COMPOSE_PROJECT_NAME="trajir-live-$(printf '%s' "$ROOT" | cksum | cut -d' ' -f1)"
fi
export COMPOSE_PROJECT_NAME

# Host ports published by docker-compose.live.yml (loopback only). Override per
# checkout to run more than one stack at a time.
POSTGRES_HOST_PORT="${POSTGRES_HOST_PORT:-5432}"
MINIO_API_HOST_PORT="${MINIO_API_HOST_PORT:-9000}"
MINIO_CONSOLE_HOST_PORT="${MINIO_CONSOLE_HOST_PORT:-9001}"
TEMPORAL_HOST_PORT="${TEMPORAL_HOST_PORT:-7233}"
for port_var in POSTGRES_HOST_PORT MINIO_API_HOST_PORT MINIO_CONSOLE_HOST_PORT TEMPORAL_HOST_PORT; do
  port_val="${!port_var}"
  if ! [[ "$port_val" =~ ^[0-9]{1,5}$ ]] || (( 10#$port_val < 1 || 10#$port_val > 65535 )); then
    echo "$port_var must be a TCP port between 1 and 65535, got: $port_val" >&2
    exit 2
  fi
  export "$port_var"="$port_val"
done

PYTHON_BIN="${PYTHON:-${PYTHON_BIN:-}}"
if [[ -z "$PYTHON_BIN" ]]; then
  if command -v python3 >/dev/null 2>&1; then
    PYTHON_BIN="python3"
  elif command -v python >/dev/null 2>&1; then
    PYTHON_BIN="python"
  fi
fi

urlencode() {
  local string="${1:-}"
  if [[ -n "$PYTHON_BIN" ]]; then
    "$PYTHON_BIN" -c 'import sys
try:
    import urllib.parse as up; sys.stdout.write(up.quote(sys.argv[1], safe=""))
except Exception:
    import urllib as up; sys.stdout.write(up.quote(sys.argv[1], safe=""))' "$string"
  else
    local strlen=${#string}
    local encoded=""
    local c
    for (( pos=0 ; pos<strlen ; pos++ )); do
      c="${string:$pos:1}"
      case "$c" in
        [-_.~a-zA-Z0-9] ) encoded+="$c" ;;
        * ) printf -v hex '%%%02X' "'$c"; encoded+="$hex" ;;
      esac
    done
    printf '%s' "$encoded"
  fi
}

if [[ -z "${TRAJIR_DATABASE_URL:-}" ]]; then
  enc_user="$(urlencode "$POSTGRES_USER")"
  enc_pass="$(urlencode "$POSTGRES_PASSWORD")"
  enc_db="$(urlencode "$POSTGRES_DB")"
  export TRAJIR_DATABASE_URL="postgresql://${enc_user}:${enc_pass}@127.0.0.1:${POSTGRES_HOST_PORT}/${enc_db}"
else
  export TRAJIR_DATABASE_URL
fi
export TRAJIR_S3_ENDPOINT_URL="${TRAJIR_S3_ENDPOINT_URL:-http://127.0.0.1:${MINIO_API_HOST_PORT}}"
export TRAJIR_S3_BUCKET="${TRAJIR_S3_BUCKET:-trajir}"
export AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-$MINIO_ROOT_USER}"
export AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-$MINIO_ROOT_PASSWORD}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-us-east-1}"
export TEMPORAL_HOSTPORT="${TEMPORAL_HOSTPORT:-localhost:${TEMPORAL_HOST_PORT}}"

is_loopback() {
  local target="$1"
  local pattern='^([a-zA-Z][a-zA-Z0-9+.-]*://)?([^@/]*@)?(127(\.[0-9]+){3}|localhost|\[::1\]|::1)(:[0-9]+)?(/.*)?$'
  if [[ "$target" =~ $pattern ]]; then
    return 0
  fi
  return 1
}

if [[ "$POSTGRES_PASSWORD" == "trajir" ]] || [[ "$AWS_SECRET_ACCESS_KEY" == "minioadmin" ]]; then
  if ! is_loopback "$TRAJIR_DATABASE_URL" || ! is_loopback "$TRAJIR_S3_ENDPOINT_URL"; then
    echo "WARNING: default development credentials detected on non-loopback endpoint." >&2
    echo "Do not use default credentials on public or untrusted networks." >&2
  fi
fi

if [[ "$SKIP_UP" -eq 0 ]]; then
  echo "==> docker compose up (postgres + minio$( [[ $WITH_TEMPORAL -eq 1 ]] && echo ' + temporal' )) [project: $COMPOSE_PROJECT_NAME]"
  if [[ "$WITH_TEMPORAL" -eq 1 ]]; then
    docker compose -f docker-compose.live.yml up -d
  else
    docker compose -f docker-compose.live.yml up -d postgres minio
  fi

  echo "==> wait postgres healthy"
  for i in $(seq 1 60); do
    if docker compose -f docker-compose.live.yml exec -T postgres pg_isready -U "$POSTGRES_USER" -d "$POSTGRES_DB" >/dev/null 2>&1; then
      break
    fi
    sleep 2
    if [[ "$i" -eq 60 ]]; then
      echo "postgres not ready" >&2
      exit 1
    fi
  done

  echo "==> wait minio healthy"
  minio_live_url="http://127.0.0.1:${MINIO_API_HOST_PORT}/minio/health/live"
  for i in $(seq 1 60); do
    if curl -sf "$minio_live_url" >/dev/null; then
      break
    fi
    sleep 2
    if [[ "$i" -eq 60 ]]; then
      echo "minio not ready" >&2
      exit 1
    fi
  done
fi

if [[ "$UP_ONLY" -eq 1 ]]; then
  echo "stack is up; exiting (--up-only)"
  exit 0
fi

echo "==> ensure MinIO bucket exists"
if [[ -z "$PYTHON_BIN" ]]; then
  echo "neither python3 nor python found on PATH" >&2
  exit 1
fi
"$PYTHON_BIN" - <<'PY'
import os
from trajectory_ir.drivers.s3.cas import build_s3_client_from_env

bucket = os.environ["TRAJIR_S3_BUCKET"]
client = build_s3_client_from_env()
try:
    client.head_bucket(Bucket=bucket)
    print(f"bucket exists: {bucket}")
except Exception:
    client.create_bucket(Bucket=bucket)
    print(f"bucket created: {bucket}")
PY

echo "==> Python live Postgres"
"$PYTHON_BIN" -m pytest test/integration/test_postgres_live.py -q

echo "==> Python live MinIO"
"$PYTHON_BIN" -m pytest test/integration/test_s3_minio_live.py -q

echo "==> Go live Postgres"
( cd go && go test ./trajir/postgres/... -count=1 )

echo "==> Go live S3 CAS"
( cd go && go test ./trajir/cas -run TestLiveS3StoreFromEnvRoundTrip -count=1 )

if [[ "$WITH_TEMPORAL" -eq 1 ]]; then
  echo "==> Go Temporal integration"
  ( cd go && go test -tags=temporal_integration ./trajir/durable/temporal -count=1 -v )
else
  echo "==> skip Temporal (pass --with-temporal to enable)"
fi

echo "OK: live matrix passed"
