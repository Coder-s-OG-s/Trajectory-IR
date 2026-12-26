"""scripts/release_binaries.sh, called the way release.yml calls it."""

import os
import subprocess
import sys
import zipfile
from pathlib import Path

import pytest

ROOT = Path(__file__).resolve().parents[2]

# Stands in for `go build` and writes the file named after -o, so this covers the
# packaging steps without compiling every target.
FAKE_GO = """#!/usr/bin/env bash
while [[ $# -gt 0 ]]; do
  if [[ "$1" == "-o" ]]; then
    echo "$GOOS/$GOARCH" > "$2"
    exit 0
  fi
  shift
done
exit 1
"""


@pytest.mark.skipif(sys.platform == "win32", reason="release.yml runs the script on Linux")
def test_relative_out_dir_gets_every_archive(tmp_path):
    go = tmp_path / "bin" / "go"
    go.parent.mkdir()
    go.write_text(FAKE_GO, encoding="utf-8")
    go.chmod(0o755)

    result = subprocess.run(
        ["bash", str(ROOT / "scripts" / "release_binaries.sh"), "v9.9.9", "dist-go"],
        capture_output=True,
        text=True,
        cwd=tmp_path,
        env={**os.environ, "PATH": f"{go.parent}{os.pathsep}{os.environ['PATH']}"},
    )
    assert result.returncode == 0, result.stderr

    out = tmp_path / "dist-go"
    unix = [f"trajir_v9.9.9_{t}.tar.gz" for t in ("linux_amd64", "linux_arm64")]
    unix += [f"trajir_v9.9.9_{t}.tar.gz" for t in ("darwin_amd64", "darwin_arm64")]
    windows = [f"trajir_v9.9.9_{t}.zip" for t in ("windows_amd64", "windows_arm64")]
    assert {p.name for p in out.iterdir()} == {*unix, *windows, "SHA256SUMS"}

    name = "trajir_v9.9.9_windows_amd64"
    with zipfile.ZipFile(out / f"{name}.zip") as zf:
        assert f"{name}/trajir.exe" in zf.namelist()
