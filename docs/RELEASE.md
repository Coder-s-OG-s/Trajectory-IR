# Release process (maintainers)

How to cut a GitHub release and optionally publish to PyPI. **Do not** push tags
from unreviewed automation. Package owner credentials never belong in the repo.

## Automated dist on `v*` tags (#147 / #153)

Workflow: [`.github/workflows/release.yml`](../.github/workflows/release.yml)

On every push of a tag matching `v*`:

1. Build sdist + wheel (`python -m build`)
2. `twine check dist/*`
3. Generate CycloneDX SBOMs into `dist/` (syft, pinned by sha256)
4. Attest build provenance for `dist/*` (Sigstore keyless via GitHub OIDC), copy
   the bundle to `dist/trajectory_ir-<tag>.sigstore.json`, and write its DSSE
   envelope to `dist/trajectory_ir-<tag>.intoto.jsonl`
5. Build the `trajir` binaries and `SHA256SUMS` into `dist-go/`, attest them, and
   add `trajir-<tag>.sigstore.json` and `trajir-<tag>.intoto.jsonl`
6. Upload Actions artifacts (`python-dist`, `go-binaries`)
7. Once both builds pass, the `github-release` job attaches `dist/*` and `dist-go/*`
   to a draft release and publishes it (`softprops/action-gh-release`)

All files go up in that one job because release immutability is on for this
repository. A release locks its assets and its tag when it is published. **Do not
create or publish the release by hand before the workflow finishes**, or it locks
without the files. The title and notes can still be edited afterwards. If a published
release is wrong, ship a new patch version.

If `github-release` fails partway, it can leave a draft with some of the files.
**Re-run the failed job; do not publish that draft by hand.** The re-run reuses the
draft, uploads every file again, and then publishes. Publishing it by hand locks the
release incomplete, and the tag cannot be used again.

### Verify after a tag push (#153 / #159)

```bash
# Workflow must be green
gh run list --workflow=release.yml --limit 5

# Release must list wheel + sdist assets (not empty)
gh release view vX.Y.Z --json assets,url

# Provenance must verify (download the wheel first; see SECURITY.md section 3G)
gh attestation verify trajectory_ir-X.Y.Z-py3-none-any.whl \
  --repo Coder-s-OG-s/Trajectory-IR \
  --signer-workflow Coder-s-OG-s/Trajectory-IR/.github/workflows/release.yml
```

The release must also list `trajectory_ir-vX.Y.Z.sigstore.json`,
`trajectory_ir-vX.Y.Z.intoto.jsonl`, `trajir-vX.Y.Z.sigstore.json` and
`trajir-vX.Y.Z.intoto.jsonl`. Scorecard Signed-Releases looks at the last five
releases and gives full credit only to one with an `.intoto.jsonl` file. Consumer
verification steps live in [SECURITY.md](../SECURITY.md#g-verifying-release-artifacts).

**History:** `v0.2.0` was cut as a Phase 1B library tag without release.yml
assets (empty asset list). **`v0.2.1`** is the Phase 1C proof cut for #159:
green `Release` workflow + non-empty wheel/sdist.

If the workflow is green but assets are missing, check that a GitHub Release
object exists for the tag (the action creates it) and that
`permissions: contents: write` remains on the `github-release` job.

## Preconditions

1. `main` is green (Quality + Go green on the merge commit / latest PR).
2. CHANGELOG has a version section that matches what you intend to ship.
3. Working tree clean; `git pull origin main`.
4. You have rights to push tags and (for PyPI) upload the project.
5. After the tag push: confirm **Release** workflow green and assets attached.

## Version numbers

| Surface | Where | Notes |
|---------|--------|--------|
| Python package | `pyproject.toml` → `project.version` | Current line: `0.4.1`. Tag `v0.4.1` from the commit that contains this line |
| Git tag | `v0.2.0` Phase 1B; `v0.2.1` Phase 1C harden; `v0.2.2`; `v0.3.0`; `v0.4.0`; **`v0.4.1`** next | Prefer `v` prefix. Do not move a tag that was already pushed. `v0.4.0` stays on `4e50c400` |
| Go module | `go/go.mod` | Tag `go/v0.4.1` on the same commit as `v0.4.1`. `go/v0.4.0` stays where it was |

### Choosing 0.1.0 vs 0.1.1

`v0.1.0` is already tagged. Prefer **`v0.1.1`** for everything that landed after
that tag (Phase B CI, reliability fixes, optional adoption demo / E2E docs).

1. Keep `v0.1.0` as the first library surface snapshot.
2. Ship **`0.1.1`** when CHANGELOG `[Unreleased]` is accurate, optional fold-in
   PRs are merged or deferred, `pyproject.toml` version is bumped, and CI is green.
3. Draft notes: [RELEASE_NOTES_0.1.1.md](RELEASE_NOTES_0.1.1.md).

Do not move an already pushed tag. Prefer a new patch version.

## Steps for a GitHub release (example v0.2.0)

```bash
git checkout main
git pull origin main

# After version bump in pyproject.toml and CHANGELOG [0.2.0] section:
git tag -a v0.2.0 -m "Trajectory IR v0.2.0 Phase 1B Go primary SDK"

git push origin v0.2.0
```

Wait for **release.yml** to publish the **GitHub Release** for the tag, then edit it:

1. Title: `v0.2.0` (or the version you are cutting)
2. Body: paste or adapt [RELEASE_NOTES_0.2.0.md](RELEASE_NOTES_0.2.0.md)
   (older notes: [RELEASE_NOTES_0.1.1.md](RELEASE_NOTES_0.1.1.md), [RELEASE_NOTES_0.1.0.md](RELEASE_NOTES_0.1.0.md))
3. Leave the files alone. **release.yml** attached them, and an immutable release
   does not accept more. Source zip remains automatic from GitHub.
4. Confirm assets: `gh release view vX.Y.Z --json assets`

### Historical: v0.1.0

```bash
git tag -a v0.1.0 -m "Trajectory IR v0.1.0 — Phase 1A library surface (R01–R08, dual .tir)"
git push origin v0.1.0
```

## Publish to PyPI (optional but tracked)

PyPI is **not** required for the git tag to be a valid release. When you are ready
to make `pip install trajectory-ir` work for outsiders:

### One time setup

1. Create or use a PyPI project named consistently with `pyproject.toml` (`trajectory-ir`).
2. Prefer **Trusted Publishing** (GitHub Actions OIDC) or a PyPI API token stored
   only in the package owner’s secret store. Never commit tokens.
3. Confirm the package name is still available (or you own it).

### Build and upload (manual)

From a clean checkout of the **tagged** commit:

```bash
git checkout v0.1.0
python -m venv .venv-release
# Windows: .\.venv-release\Scripts\activate
# Unix:    source .venv-release/bin/activate
pip install -U pip build twine
python -m build
# Inspect dist/ — sdist and wheel for trajectory-ir 0.1.0
twine check dist/*
# Upload only with owner credentials:
# twine upload dist/*
```

### Smoke after upload

```bash
python -m venv .venv-smoke
# activate venv
pip install trajectory-ir==0.1.0
python -c "import trajectory_ir; print('ok')"
# Optional: clone still needed for conformance suite paths; at minimum import works.
```

### Trusted Publishing

`.github/workflows/release.yml` can upload the wheel and sdist on a `v*` tag.
The publish job runs after `github-release` succeeds, and only when the repository
variable `ENABLE_PYPI` is `true`.
It uses GitHub's OIDC token. It does not read a PyPI password from the repo.

Before you set that variable:

1. Sign in to the PyPI account that will own the project. Under Publishing, add a
   pending publisher: project `trajectory-ir`, owner `Coder-s-OG-s`, repository
   `Trajectory-IR`, workflow `release.yml`, environment `pypi`. There is no empty
   project to create first, because the first upload creates it. A pending
   publisher does not reserve the name, so add it shortly before the release.
2. Check that the `pypi` environment under Settings, Environments still has a
   required reviewer. Without one, any `v*` tag publishes with no approval.
3. Set the repository variable `ENABLE_PYPI` to `true`.

The next tag then waits for that approval and uploads the wheel and sdist. After
the first upload, add a second owner to the project on PyPI.

The page on PyPI is [`pkg/README.md`](../pkg/README.md), not the root README. PyPI
does not resolve relative links, and a page cannot be edited after the upload, so
use full URLs there. `test/unit/test_pypi_readme.py` checks the links and runs the
example.

The job only uploads a final `vX.Y.Z` tag. Any other tag (for example
`v0.4.0-rc1` or `v0.4.0rc1`) still builds and attaches to the GitHub release,
but the upload step is skipped. The job fails, and uploads nothing, if the tag
does not match the version in `pyproject.toml`. A PyPI version cannot be
uploaded twice, so bump the version before tagging. Until that upload exists,
QUICKSTART and the README keep the clone install. `pip install trajectory-ir`
still returns 404.

## After the release

1. Confirm the GitHub Release page renders.
2. If something critical was missed, ship `0.1.1` rather than moving the tag.
3. When PyPI is live, update QUICKSTART install section to show `pip install trajectory-ir`
   as the primary path and keep the git clone path for contributors.
4. Open or continue issues under a clean Unreleased CHANGELOG section.

## Checklist

1. [ ] CHANGELOG section accurate for the version you tag
2. [ ] `pyproject.toml` version matches the tag (without the `v` prefix)
3. [ ] Annotated tag pushed
4. [ ] GitHub Release published
5. [ ] (Optional) PyPI wheel uploaded and smoke install works
6. [ ] Announce with install from git or PyPI link
