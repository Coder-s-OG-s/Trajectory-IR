# CI pins (hash-locked)

These files hash-pin everything CI installs with pip, for OpenSSF Scorecard
Pinned-Dependencies: workflow CLI tools, pip itself, and the project's
dependency tree.

## CLI tools

Regenerate (Python 3.12):

```bash
pip install pip-tools
echo 'dco-check==0.5.1' > /tmp/in.txt
pip-compile --generate-hashes --allow-unsafe -o dco-check.txt /tmp/in.txt
```

Same pattern for `build`, `pip-audit` (+ `setuptools`), `zizmor`,
`pip-licenses`, and `release-build` (`build` + `twine`).

## pip

`pip.txt` replaces `pip install --upgrade pip` in every workflow. Bump the
version in the regenerate line at the top of the file and run it.

## Project dependencies

`project-dev.txt` (dev + postgres + s3 extras) and `project-runtime.txt`
(postgres + s3 extras) lock the tree from `pyproject.toml`. CI installs a lock
with `--require-hashes`, then the package with `pip install --no-deps -e .`.
Both are universal locks, so the Python 3.11 and 3.12 jobs share them.

Regenerate from the repo root after changing dependencies in `pyproject.toml`,
or when pip-audit flags a locked version:

```bash
uv pip compile pyproject.toml --extra dev --extra postgres --extra s3 --universal --python-version 3.11 --generate-hashes -o .github/ci-requirements/project-dev.txt
uv pip compile pyproject.toml --extra postgres --extra s3 --universal --python-version 3.11 --generate-hashes -o .github/ci-requirements/project-runtime.txt
```

Add `--upgrade` to move every package to its latest version.
