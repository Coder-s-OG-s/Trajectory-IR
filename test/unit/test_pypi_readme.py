"""pkg/README.md is the project page on PyPI.

PyPI does not resolve relative links, and a page cannot be changed after the
upload without a new version, so a mistake there is worth catching in CI.
"""

import os
import re
import subprocess
import sys
import tomllib
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
REPO = "Coder-s-OG-s/Trajectory-IR"


def _page() -> str:
    with open(ROOT / "pyproject.toml", "rb") as f:
        readme = tomllib.load(f)["project"]["readme"]
    return (ROOT / readme).read_text(encoding="utf-8")


def _urls() -> list[str]:
    found = re.findall(r'\]\(([^)\s]+)|(?:src|href|srcset)="([^"]+)"', _page())
    return [markdown or html for markdown, html in found]


def test_links_and_images_are_absolute():
    urls = _urls()
    assert urls
    assert [u for u in urls if not u.startswith("https://")] == []


def test_links_into_this_repo_point_at_real_files():
    prefixes = (
        f"https://github.com/{REPO}/blob/main/",
        f"https://raw.githubusercontent.com/{REPO}/main/",
    )
    paths = [u.removeprefix(p) for u in _urls() for p in prefixes if u.startswith(p)]
    assert paths
    assert [p for p in paths if not (ROOT / p).is_file()] == []


def test_example_runs_on_a_base_install(tmp_path):
    (example,) = re.findall(r"```python\n(.*?)```", _page(), re.S)
    # sys.modules['dbos'] = None makes `import dbos` fail as if it were not installed.
    result = subprocess.run(
        [sys.executable, "-c", "import sys\nsys.modules['dbos'] = None\n" + example],
        capture_output=True,
        text=True,
        cwd=tmp_path,
        env={**os.environ, "PYTHONPATH": str(ROOT / "pkg")},
    )
    assert result.returncode == 0, result.stderr
    assert result.stdout.splitlines()[0] == "hi"
    assert "TOOL_RESULT" in result.stdout
