# Live integration Docker sandbox

Vacant local stack for **Postgres NodeLog**, **MinIO S3 CAS**, and **Temporal**
(Go durable). Offline unit and conformance tests do **not** need this.

Compose file (repo root): [`docker-compose.live.yml`](../docker-compose.live.yml)

All published ports are bound strictly to `127.0.0.1` (loopback) to avoid exposing
development services to external networks. Credentials can be customized by copying
[`.env.example`](../.env.example) to `.env` in the repository root.

Tracked under Phase 1C: [#154](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/154),
smoke automation [#160](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/160).

## Prerequisites

- Docker Desktop (or Docker Engine) with a **running Linux engine**
  - Confirm: `docker version` shows a **Server** version (not only Client)
  - On Windows, if the Server section is missing, wait until `wsl -l -v`
    shows `docker-desktop` as **Running**, then re-check `docker version`
- Go 1.26.0 or newer (the module pins toolchain 1.26.11) and Python 3.11+ with `pip install -e ".[dev,postgres,s3]"`
- Free host ports: `5432`, `9000`, `9001`, `7233` (7233 only if Temporal is up).
  These are the defaults; see [Running more than one checkout](#running-more-than-one-checkout)
  to change them.

## One command smoke (preferred)

From the repository root, with Docker **Server** healthy:

```bash
# Unix
chmod +x scripts/run_live_matrix.sh
./scripts/run_live_matrix.sh              # Postgres + MinIO + live tests
./scripts/run_live_matrix.sh --with-temporal   # also Temporal integration
./scripts/run_live_matrix.sh --up-only         # start stack only
```

```powershell
# Windows PowerShell
.\scripts\run_live_matrix.ps1
.\scripts\run_live_matrix.ps1 -WithTemporal
.\scripts\run_live_matrix.ps1 -UpOnly
```

The script:

1. Starts compose services (postgres + minio; Temporal optional)
2. Waits until Postgres and MinIO answer health probes
3. Creates the `trajir` bucket via Python (`trajectory_ir.drivers.s3`) if missing
4. Runs Python and Go live tests

## Running more than one checkout

Containers carry no fixed names, so they are scoped to the Compose project name:

- `scripts/run_live_matrix.sh|.ps1` default `COMPOSE_PROJECT_NAME` to
  `trajir-live-<hash of the checkout path>`, so two checkouts (even ones with the
  same directory name) never reuse or recreate each other's containers.
  Set `COMPOSE_PROJECT_NAME` yourself (environment or `.env`) to override it.
- Published host ports are fixed per machine, so each concurrent checkout needs
  its own. Set these in the environment or in that checkout's `.env`
  (defaults in parentheses; every port stays bound to `127.0.0.1`):

  | Variable | Default | Service |
  | --- | --- | --- |
  | `POSTGRES_HOST_PORT` | `5432` | Postgres |
  | `MINIO_API_HOST_PORT` | `9000` | MinIO S3 API |
  | `MINIO_CONSOLE_HOST_PORT` | `9001` | MinIO console |
  | `TEMPORAL_HOST_PORT` | `7233` | Temporal frontend |

  The scripts derive `TRAJIR_DATABASE_URL`, `TRAJIR_S3_ENDPOINT_URL`,
  `TEMPORAL_HOSTPORT` and their health probes from these. If you set those three
  variables yourself, they win, so keep them consistent with the ports.

```bash
# checkout A (defaults)
./scripts/run_live_matrix.sh --up-only

# checkout B, in its own directory
POSTGRES_HOST_PORT=15432 MINIO_API_HOST_PORT=19000 MINIO_CONSOLE_HOST_PORT=19001 \
  ./scripts/run_live_matrix.sh --up-only
```

Manual `docker compose` commands (below) use Compose's default project name (the
directory name) unless `COMPOSE_PROJECT_NAME` is set. To manage the same stack the
scripts started, export the same `COMPOSE_PROJECT_NAME` (the scripts print it on
the `==> docker compose up` line) or set it in `.env`.

## Manual start

```bash
docker compose -f docker-compose.live.yml up -d postgres minio
# full stack including Temporal:
# docker compose -f docker-compose.live.yml up -d
docker compose -f docker-compose.live.yml ps
```

Wait until services are healthy:

```bash
docker compose -f docker-compose.live.yml exec postgres pg_isready -U trajir -d trajir
curl -sf http://127.0.0.1:9000/minio/health/live
```

MinIO healthcheck is defined in compose (`curl` against `/minio/health/live`).
The bucket is **not** created by a one-shot `mc` container (tags on Docker Hub
have disappeared mid-stream); create it with the smoke script or:

```bash
export TRAJIR_S3_ENDPOINT_URL=http://127.0.0.1:9000
export TRAJIR_S3_BUCKET=trajir
export AWS_ACCESS_KEY_ID=minioadmin
export AWS_SECRET_ACCESS_KEY=minioadmin
python -c "from trajectory_ir.drivers.s3.cas import build_s3_client_from_env; c=build_s3_client_from_env(); c.create_bucket(Bucket='trajir')"
```

Temporal may take longer on first pull. Frontend: `localhost:7233`.

## Environment
 
Default values for local execution are shown below. To customize credentials, copy
[`.env.example`](../.env.example) to `.env` in the repository root. The smoke scripts
load `.env` automatically if present.

### Credential Consistency and Synchronization

When customizing container credentials via `.env` or the environment:
- **MinIO & S3 credentials**: The client S3 credentials (`AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY`) must match the container root credentials (`MINIO_ROOT_USER` and `MINIO_ROOT_PASSWORD`). In `.env.example`, the `AWS_*` credentials are intentionally commented out so the smoke scripts default them directly from `MINIO_ROOT_*`, preventing client authentication desynchronization.
- **Database connection string**: `TRAJIR_DATABASE_URL` is derived by the smoke scripts from `POSTGRES_USER`, `POSTGRES_PASSWORD`, and `POSTGRES_DB` (`postgresql://<user>:<password>@127.0.0.1:5432/<db>`). The scripts automatically URL-encode user, password, and database components so passwords containing reserved characters (such as `@`, `:`, `/`, `#`, `?`, `%`, etc.) do not corrupt connection string URI parsing. If manually constructing `TRAJIR_DATABASE_URL`, ensure reserved characters in credentials are percent-encoded.
- **Temporal persistence**: `TEMPORAL_POSTGRES_USER`, `TEMPORAL_POSTGRES_PASSWORD`, and `TEMPORAL_POSTGRES_DB` configure the PostgreSQL database for Temporal auto-setup. If the persistence database is renamed, `TEMPORAL_POSTGRES_VISIBILITY_DB` (or `VISIBILITY_DBNAME`) can also be customized (defaults to `temporal_visibility`).

Export these for manual live tests (Unix shell):

```bash
export TRAJIR_DATABASE_URL=postgresql://trajir:trajir@127.0.0.1:5432/trajir
export TRAJIR_S3_ENDPOINT_URL=http://127.0.0.1:9000
export TRAJIR_S3_BUCKET=trajir
export AWS_ACCESS_KEY_ID=minioadmin
export AWS_SECRET_ACCESS_KEY=minioadmin
export AWS_DEFAULT_REGION=us-east-1
export TEMPORAL_HOSTPORT=localhost:7233
```

PowerShell:

```powershell
$env:TRAJIR_DATABASE_URL = "postgresql://trajir:trajir@127.0.0.1:5432/trajir"
$env:TRAJIR_S3_ENDPOINT_URL = "http://127.0.0.1:9000"
$env:TRAJIR_S3_BUCKET = "trajir"
$env:AWS_ACCESS_KEY_ID = "minioadmin"
$env:AWS_SECRET_ACCESS_KEY = "minioadmin"
$env:AWS_DEFAULT_REGION = "us-east-1"
$env:TEMPORAL_HOSTPORT = "localhost:7233"
```

## Live matrix commands (manual)

### Python (reference port)

```bash
pip install -e ".[dev,postgres,s3]"
pytest test/integration/test_postgres_live.py -q
pytest test/integration/test_s3_minio_live.py -q
```

### Go (primary)

```bash
cd go
go test ./trajir/postgres/... -count=1 -v
go test ./trajir/cas -run TestLiveS3StoreFromEnvRoundTrip -count=1 -v
go test -tags=temporal_integration ./trajir/durable/temporal -count=1 -v
```

## Teardown

```bash
docker compose -f docker-compose.live.yml down -v
```

## Partial stack

Postgres + MinIO only (default for the smoke script):

```bash
docker compose -f docker-compose.live.yml up -d postgres minio
```

## Windows Docker Desktop note

If `docker compose` fails with a missing `dockerDesktopLinuxEngine` pipe, the
Linux engine dropped. Restart Docker Desktop and wait until
`docker version` prints a **Server** version before re-running the smoke script.

## Related

- [CONTRIBUTING.md](../CONTRIBUTING.md)
- [E2E_POSTGRES_CAS_THIN.md](E2E_POSTGRES_CAS_THIN.md)
- [PHASE_1C_STATUS.md](PHASE_1C_STATUS.md)
- [go/QUICKSTART.md](../go/QUICKSTART.md)
