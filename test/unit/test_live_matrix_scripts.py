"""Unit tests for live matrix scripts, environment handling, and compose definitions."""

import os
import re
import shutil
import stat
import subprocess
import urllib.parse
from pathlib import Path

import pytest
import yaml

REPO_ROOT = Path(__file__).resolve().parent.parent.parent
COMPOSE_FILE = REPO_ROOT / "docker-compose.live.yml"
ENV_EXAMPLE = REPO_ROOT / ".env.example"
SH_SCRIPT = REPO_ROOT / "scripts" / "run_live_matrix.sh"
PS1_SCRIPT = REPO_ROOT / "scripts" / "run_live_matrix.ps1"

LOOPBACK_PATTERN = re.compile(
    r"^([a-zA-Z][a-zA-Z0-9+.-]*://)?([^@/]*@)?(127(\.[0-9]+){3}|localhost|\[::1\]|::1)(:[0-9]+)?(/.*)?$"
)


def is_loopback(url: str) -> bool:
    return bool(LOOPBACK_PATTERN.match(url))


class TestLoopbackValidation:
    """Validate loopback detection regex used in run_live_matrix.sh and .ps1."""

    def test_loopback_valid_endpoints(self):
        valid = [
            "http://127.0.0.1:9000",
            "http://localhost:9000",
            "http://127.0.0.2:5432",
            "http://[::1]:9000",
            "http://::1:9000",
            "127.0.0.1:5432",
            "localhost:7233",
            "postgresql://trajir:trajir@127.0.0.1:5432/trajir",
            "postgresql://trajir:trajir@localhost:5432/trajir",
            "postgresql://user%40domain:p%40ss%3Aword@127.0.0.1:5432/trajir",
            "postgresql://user:pass@127.0.0.1/db?sslmode=disable",
        ]
        for ep in valid:
            assert is_loopback(ep), f"Expected {ep} to be detected as loopback"

    def test_loopback_rejects_external_endpoints(self):
        invalid = [
            "http://192.168.1.100:9000",
            "http://example.com:9000",
            "postgresql://trajir:trajir@db.internal:5432/trajir",
            "postgresql://trajir:trajir@0.0.0.0:5432/trajir",
            "http://10.0.0.1:9000",
            "http://169.254.169.254:80",
            "http://172.17.0.2:9000",
        ]
        for ep in invalid:
            assert not is_loopback(ep), f"Expected {ep} to NOT be detected as loopback"


class TestDatabaseUrlEncoding:
    """Verify URL encoding for database credentials to prevent DSN corruption."""

    def test_urlencoding_special_characters(self):
        user = "trajir_user@corp"
        password = "p@ss:w/ord#?%&"
        db = "trajir/db#1"

        encoded_user = urllib.parse.quote(user, safe="")
        encoded_password = urllib.parse.quote(password, safe="")
        encoded_db = urllib.parse.quote(db, safe="")

        assert encoded_user == "trajir_user%40corp"
        assert encoded_password == "p%40ss%3Aw%2Ford%23%3F%25%26"
        assert encoded_db == "trajir%2Fdb%231"

        dsn = f"postgresql://{encoded_user}:{encoded_password}@127.0.0.1:5432/{encoded_db}"

        # Ensure loopback check passes with encoded credentials
        assert is_loopback(dsn)

        # Ensure standard URI parsers parse host and credentials accurately
        parsed = urllib.parse.urlsplit(dsn)
        assert parsed.hostname == "127.0.0.1"
        assert parsed.port == 5432
        assert urllib.parse.unquote(parsed.username) == user
        assert urllib.parse.unquote(parsed.password) == password
        assert urllib.parse.unquote(parsed.path.lstrip("/")) == db

    def test_unencoded_special_chars_break_unquoted_uri(self):
        # Demonstrates why encoding is strictly necessary:
        # An unencoded '@' in password splits the URI at the wrong place
        broken_dsn = "postgresql://trajir:p@ssword@127.0.0.1:5432/trajir"
        assert not is_loopback(broken_dsn)


class TestEnvParsingLogic:
    """Verify .env file quote and key parsing behavior."""

    def test_quote_stripping_only_outer_matching(self):
        def parse_val(raw_val: str) -> str:
            val = raw_val.strip()
            if (val.startswith('"') and val.endswith('"') and len(val) >= 2) or (
                val.startswith("'") and val.endswith("'") and len(val) >= 2
            ):
                return val[1:-1]
            return val

        assert parse_val('"simple"') == "simple"
        assert parse_val("'single'") == "single"
        assert parse_val("\"mismatched'") == "\"mismatched'"
        assert parse_val("'mismatched\"") == "'mismatched\""
        assert parse_val('"{"nested": "json"}"') == '{"nested": "json"}'
        assert parse_val('unquoted"middle') == 'unquoted"middle'
        assert parse_val("") == ""

    def test_valid_env_key_names(self):
        valid_key_pattern = re.compile(r"^[a-zA-Z_][a-zA-Z0-9_]*$")
        assert valid_key_pattern.match("POSTGRES_USER")
        assert valid_key_pattern.match("_SECRET_KEY_123")
        assert not valid_key_pattern.match("123_INVALID")
        assert not valid_key_pattern.match("POSTGRES-USER")
        assert not valid_key_pattern.match("POSTGRES.USER")


class TestCredentialSynchronization:
    """Verify credential sync between MinIO root credentials and AWS client credentials."""

    def test_env_example_comments_out_aws_credentials(self):
        content = ENV_EXAMPLE.read_text(encoding="utf-8")
        lines = [line.strip() for line in content.splitlines()]

        # Active assignments should not include AWS_ACCESS_KEY_ID or AWS_SECRET_ACCESS_KEY
        active_assignments = [line for line in lines if not line.startswith("#") and "=" in line]
        active_keys = [line.split("=", 1)[0].strip() for line in active_assignments]

        assert "MINIO_ROOT_USER" in active_keys
        assert "MINIO_ROOT_PASSWORD" in active_keys
        assert "AWS_ACCESS_KEY_ID" not in active_keys, "AWS_ACCESS_KEY_ID should be commented out"
        assert "AWS_SECRET_ACCESS_KEY" not in active_keys, (
            "AWS_SECRET_ACCESS_KEY should be commented out"
        )

    def test_script_sync_defaults(self):
        # Simulated shell/pwsh fallback logic
        minio_user = "custom_minio_user"
        minio_pass = "custom_minio_pass"
        env = {}

        aws_id = env.get("AWS_ACCESS_KEY_ID", minio_user)
        aws_secret = env.get("AWS_SECRET_ACCESS_KEY", minio_pass)

        assert aws_id == "custom_minio_user"
        assert aws_secret == "custom_minio_pass"


class TestDockerComposeHealthchecks:
    """Verify docker-compose.live.yml healthchecks use execve CMD list syntax."""

    def test_healthchecks_avoid_cmd_shell(self):
        compose_content = yaml.safe_load(COMPOSE_FILE.read_text(encoding="utf-8"))
        services = compose_content.get("services", {})

        for svc_name in ("postgres", "temporal-postgres"):
            svc = services.get(svc_name, {})
            healthcheck = svc.get("healthcheck", {})
            test_cmd = healthcheck.get("test")

            assert isinstance(test_cmd, list), f"{svc_name} healthcheck test should be a list"
            assert test_cmd[0] == "CMD", (
                f"{svc_name} healthcheck should use CMD list syntax, got: {test_cmd[0]}"
            )
            assert "pg_isready" in test_cmd[1], f"{svc_name} healthcheck should execute pg_isready"


class TestDecoupledMinioProbe:
    """Verify scripts probe the local published MinIO port rather than TRAJIR_S3_ENDPOINT_URL."""

    def test_sh_script_probes_local_port(self):
        content = SH_SCRIPT.read_text(encoding="utf-8")
        assert (
            'minio_live_url="http://127.0.0.1:${MINIO_API_HOST_PORT}/minio/health/live"' in content
        )
        assert 'minio_live_url="${TRAJIR_S3_ENDPOINT_URL' not in content

    def test_ps1_script_probes_local_port(self):
        content = PS1_SCRIPT.read_text(encoding="utf-8")
        assert '$minioLiveUrl = "http://127.0.0.1:${minioApiHostPort}/minio/health/live"' in content
        assert '$minioLiveUrl = "$($env:TRAJIR_S3_ENDPOINT_URL' not in content


class TestTemporalComposeConfiguration:
    """Verify Temporal service configuration in docker-compose.live.yml."""

    def test_temporal_service_env(self):
        compose_content = yaml.safe_load(COMPOSE_FILE.read_text(encoding="utf-8"))
        services = compose_content.get("services", {})
        temporal_svc = services.get("temporal", {})
        env = temporal_svc.get("environment", {})

        # Ensure unused POSTGRES_DB is removed from temporal service
        assert "POSTGRES_DB" not in env, (
            "POSTGRES_DB is unused by temporalio/auto-setup and should not be set"
        )
        # Ensure DBNAME and VISIBILITY_DBNAME are parameterized
        assert "DBNAME" in env, "DBNAME should be defined for Temporal persistence DB"
        assert "VISIBILITY_DBNAME" in env, (
            "VISIBILITY_DBNAME should be parameterized for Temporal visibility DB"
        )
        assert "TEMPORAL_POSTGRES_DB" in str(env["DBNAME"])
        assert "VISIBILITY_DBNAME" in str(env["VISIBILITY_DBNAME"]) or "temporal_visibility" in str(
            env["VISIBILITY_DBNAME"]
        )


HOST_PORTS = {
    # service -> [(env var, default, container port)]
    "postgres": [("POSTGRES_HOST_PORT", "5432", "5432")],
    "minio": [
        ("MINIO_API_HOST_PORT", "9000", "9000"),
        ("MINIO_CONSOLE_HOST_PORT", "9001", "9001"),
    ],
    "temporal": [("TEMPORAL_HOST_PORT", "7233", "7233")],
}


class TestComposeIsolation:
    """Two checkouts must be able to run side by side (issue #585)."""

    def test_no_fixed_container_names(self):
        services = yaml.safe_load(COMPOSE_FILE.read_text(encoding="utf-8"))["services"]
        for name, svc in services.items():
            assert "container_name" not in svc, (
                f"{name} must not pin container_name: it is host-global and defeats "
                "Compose project isolation"
            )

    def test_host_ports_are_configurable_and_loopback_only(self):
        services = yaml.safe_load(COMPOSE_FILE.read_text(encoding="utf-8"))["services"]
        for svc_name, expected in HOST_PORTS.items():
            ports = services[svc_name]["ports"]
            assert len(ports) == len(expected)
            for mapping, (var, default, container) in zip(ports, expected, strict=True):
                assert mapping == f"127.0.0.1:${{{var}:-{default}}}:{container}", (
                    f"{svc_name}: expected loopback-bound, configurable port, got {mapping}"
                )

    def test_services_without_published_ports_stay_unpublished(self):
        services = yaml.safe_load(COMPOSE_FILE.read_text(encoding="utf-8"))["services"]
        assert "ports" not in services["temporal-postgres"]


class TestEnvExampleHostPorts:
    def test_port_variables_documented_but_inactive(self):
        content = ENV_EXAMPLE.read_text(encoding="utf-8")
        active = {
            line.split("=", 1)[0].strip()
            for line in content.splitlines()
            if line.strip() and not line.strip().startswith("#") and "=" in line
        }
        for var in (
            "POSTGRES_HOST_PORT",
            "MINIO_API_HOST_PORT",
            "MINIO_CONSOLE_HOST_PORT",
            "TEMPORAL_HOST_PORT",
            "COMPOSE_PROJECT_NAME",
        ):
            assert f"# {var}=" in content, f"{var} should be documented in .env.example"
            assert var not in active, f"{var} must stay commented out so defaults apply"

    def test_derived_endpoints_do_not_pin_default_ports(self):
        """An active URL here would silently override a changed *_HOST_PORT."""
        content = ENV_EXAMPLE.read_text(encoding="utf-8")
        active = {
            line.split("=", 1)[0].strip()
            for line in content.splitlines()
            if line.strip() and not line.strip().startswith("#") and "=" in line
        }
        assert "TRAJIR_S3_ENDPOINT_URL" not in active
        assert "TEMPORAL_HOSTPORT" not in active


class TestPowerShellHostPorts:
    def test_ps1_reads_ports_and_project_name(self):
        content = PS1_SCRIPT.read_text(encoding="utf-8")
        for var in (
            "POSTGRES_HOST_PORT",
            "MINIO_API_HOST_PORT",
            "MINIO_CONSOLE_HOST_PORT",
            "TEMPORAL_HOST_PORT",
        ):
            assert f'"{var}"' in content
        assert "$env:COMPOSE_PROJECT_NAME" in content
        assert "@127.0.0.1:${postgresHostPort}/" in content
        assert '"http://127.0.0.1:${minioApiHostPort}"' in content
        assert '"localhost:${temporalHostPort}"' in content


@pytest.mark.skipif(
    os.name == "nt" or shutil.which("bash") is None,
    reason="runs run_live_matrix.sh with POSIX shims for docker and curl",
)
class TestShellScriptRuns:
    """Run the real script against fake docker/curl and inspect what it passes on."""

    ENV_KEYS = (
        "COMPOSE_PROJECT_NAME",
        "POSTGRES_HOST_PORT",
        "MINIO_API_HOST_PORT",
        "MINIO_CONSOLE_HOST_PORT",
        "TEMPORAL_HOST_PORT",
        "TRAJIR_DATABASE_URL",
        "TRAJIR_S3_ENDPOINT_URL",
        "TEMPORAL_HOSTPORT",
    )

    @staticmethod
    def _write_exe(path: Path, body: str) -> None:
        path.write_text("#!/usr/bin/env bash\n" + body, encoding="utf-8")
        path.chmod(path.stat().st_mode | stat.S_IEXEC)

    def _checkout(self, base: Path, name: str = "Trajectory-IR") -> Path:
        root = base / name
        (root / "scripts").mkdir(parents=True)
        shutil.copy(SH_SCRIPT, root / "scripts" / "run_live_matrix.sh")
        shutil.copy(COMPOSE_FILE, root / "docker-compose.live.yml")
        return root

    def _run(self, root: Path, shim_dir: Path, log: Path, extra_env=None):
        shim_dir.mkdir(exist_ok=True)
        self._write_exe(
            shim_dir / "docker",
            f'echo "docker project=$COMPOSE_PROJECT_NAME pg=$POSTGRES_HOST_PORT '
            f"api=$MINIO_API_HOST_PORT console=$MINIO_CONSOLE_HOST_PORT "
            f'temporal=$TEMPORAL_HOST_PORT args=$*" >> "{log}"\n',
        )
        self._write_exe(shim_dir / "curl", f'echo "curl $*" >> "{log}"\n')
        env = {k: v for k, v in os.environ.items() if k not in self.ENV_KEYS}
        env["PATH"] = f"{shim_dir}{os.pathsep}{env.get('PATH', '')}"
        env.update(extra_env or {})
        return subprocess.run(
            ["bash", str(root / "scripts" / "run_live_matrix.sh"), "--up-only"],
            cwd=root,
            env=env,
            capture_output=True,
            text=True,
            timeout=60,
        )

    def test_default_ports_and_probe(self, tmp_path):
        root = self._checkout(tmp_path)
        log = tmp_path / "log"
        result = self._run(root, tmp_path / "shims", log)
        assert result.returncode == 0, result.stderr
        out = log.read_text(encoding="utf-8")
        assert "pg=5432 api=9000 console=9001 temporal=7233" in out
        assert "curl -sf http://127.0.0.1:9000/minio/health/live" in out

    def test_custom_ports_reach_compose_and_probe(self, tmp_path):
        root = self._checkout(tmp_path)
        log = tmp_path / "log"
        result = self._run(
            root,
            tmp_path / "shims",
            log,
            {
                "POSTGRES_HOST_PORT": "15432",
                "MINIO_API_HOST_PORT": "19000",
                "MINIO_CONSOLE_HOST_PORT": "19001",
                "TEMPORAL_HOST_PORT": "17233",
            },
        )
        assert result.returncode == 0, result.stderr
        out = log.read_text(encoding="utf-8")
        assert "pg=15432 api=19000 console=19001 temporal=17233" in out
        assert "curl -sf http://127.0.0.1:19000/minio/health/live" in out
        assert "http://127.0.0.1:9000" not in out

    def test_ports_from_dotenv_are_honoured(self, tmp_path):
        root = self._checkout(tmp_path)
        (root / ".env").write_text("POSTGRES_HOST_PORT=25432\nMINIO_API_HOST_PORT=29000\n")
        log = tmp_path / "log"
        result = self._run(root, tmp_path / "shims", log)
        assert result.returncode == 0, result.stderr
        out = log.read_text(encoding="utf-8")
        assert "pg=25432 api=29000" in out
        assert "curl -sf http://127.0.0.1:29000/minio/health/live" in out

    @pytest.mark.parametrize("bad", ["abc", "0", "65536", "-1", "9000;rm", ""])
    def test_invalid_port_is_rejected_before_docker_runs(self, tmp_path, bad):
        root = self._checkout(tmp_path)
        log = tmp_path / "log"
        result = self._run(root, tmp_path / "shims", log, {"MINIO_API_HOST_PORT": bad})
        if bad == "":
            # empty falls back to the default, like an unset variable
            assert result.returncode == 0, result.stderr
            return
        assert result.returncode == 2
        assert "MINIO_API_HOST_PORT must be a TCP port" in result.stderr
        assert not log.exists(), "docker must not run when a port is invalid"

    def test_same_named_checkouts_get_distinct_project_names(self, tmp_path):
        a = self._checkout(tmp_path / "a")
        b = self._checkout(tmp_path / "b")
        assert a.name == b.name
        log_a, log_b = tmp_path / "log_a", tmp_path / "log_b"
        assert self._run(a, tmp_path / "sa", log_a).returncode == 0
        assert self._run(b, tmp_path / "sb", log_b).returncode == 0

        def project(log: Path) -> str:
            m = re.search(r"project=(\S+)", log.read_text(encoding="utf-8"))
            assert m
            return m.group(1)

        assert project(log_a) != project(log_b)
        for name in (project(log_a), project(log_b)):
            # valid Compose project name: lowercase alphanumerics, '-' and '_'
            assert re.fullmatch(r"[a-z0-9][a-z0-9_-]*", name), name

    def test_project_name_is_stable_across_runs(self, tmp_path):
        root = self._checkout(tmp_path)
        names = []
        for i in range(2):
            log = tmp_path / f"log{i}"
            assert self._run(root, tmp_path / "shims", log).returncode == 0
            names.append(re.search(r"project=(\S+)", log.read_text(encoding="utf-8")).group(1))
        assert names[0] == names[1]

    def test_explicit_project_name_wins(self, tmp_path):
        root = self._checkout(tmp_path)
        log = tmp_path / "log"
        result = self._run(root, tmp_path / "shims", log, {"COMPOSE_PROJECT_NAME": "mine"})
        assert result.returncode == 0, result.stderr
        assert "project=mine " in log.read_text(encoding="utf-8")

    def test_project_name_from_dotenv_wins(self, tmp_path):
        root = self._checkout(tmp_path)
        (root / ".env").write_text("COMPOSE_PROJECT_NAME=from-dotenv\n")
        log = tmp_path / "log"
        result = self._run(root, tmp_path / "shims", log)
        assert result.returncode == 0, result.stderr
        assert "project=from-dotenv " in log.read_text(encoding="utf-8")
