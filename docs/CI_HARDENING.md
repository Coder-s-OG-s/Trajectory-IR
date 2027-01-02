# CI/CD hardening (CNCF-aligned)

How Trajectory IR strengthens contributor and maintainer CI after Phase 1C.
Grounded in CNCF TAG Security supply-chain guidance and the CNCF
[GitHub Actions CI dependency recipe card](https://www.cncf.io/blog/2026/05/04/securing-github-actions-ci-dependencies-recipe-card/).

Milestone: **[Phase CI/CD harden](https://github.com/Coder-s-OG-s/Trajectory-IR/milestone/6)**

## Principles (from CNCF / OpenSSF)

| Principle | Practice here |
|-----------|----------------|
| Least privilege | Workflows default `contents: read`; release job (not workflow top-level) gets `contents: write` |
| Trusted sources | Prefer GitHub-owned actions; Dependabot weekly for `github-actions` |
| Keep fresh | Dependabot for pip, gomod, and GitHub Actions |
| Audit the kitchen | Scorecard, zizmor (advisory), actionlint, gitleaks, dependency license scan |
| Test before ship | Existing CI gates + Go race on core packages |
| Release integrity | Wheel/sdist + CycloneDX SBOMs attached on `v*` tags |

## Current workflows

| Workflow | File | Role |
|----------|------|------|
| **CI** | `.github/workflows/ci.yml` | DCO, Quality, Package smoke, pip-audit, Go (+ race), Go fuzz (tir), Conformance, Postgres, MinIO[^minio] |
| **Release** | `.github/workflows/release.yml` | Build dist, SBOM, attach to GitHub Release |
| **Scorecard** | `.github/workflows/scorecard.yml` | OpenSSF Scorecard SARIF |
| **CodeQL** | `.github/workflows/codeql.yml` | Go + Python static analysis |
| **Security scan** | `.github/workflows/security-scan.yml` | gitleaks CLI (no paid license), actionlint, zizmor, dependency license scan (Python + Go) vs [CNCF allowlist](THIRD_PARTY_LICENSES.md) |

## Required status checks on `main`

Machine gates (classic branch protection) still require the **CI** job names
listed in [maintainer-branch-protection.md](maintainer-branch-protection.md).

**Optional to promote later** (once green and stable on every PR):

- `Secret scan (gitleaks)`
- `Workflow lint (actionlint)`
- `Go fuzz (tir)` once the 30s run stays green
- Scorecard / CodeQL are often schedule + main push; require only if they run on every PR and stay green

## Contributor path (strong defaults)

```bash
# Python reference
pip install -e ".[dev]"
ruff check pkg test conformance examples
pytest test/unit -q
pytest test/e2e conformance/ -q

# Go primary
cd go
go test ./... -count=1
go test -race ./trajir/client/... ./trajir/log/... ./trajir/resume/... -count=1
govulncheck ./...
```

Local live stack (optional): [LIVE_INTEGRATION_DOCKER.md](LIVE_INTEGRATION_DOCKER.md).

[^minio]: MinIO archived their open-source Server/Client/KES upstream: `quay.io/minio/minio`
    and Docker Hub `minio/minio` both reject pulls now, and `dl.min.io` 410s on the raw
    binary too — none of it is coming back. The `Integration (MinIO)` job runs against
    [`adobe/s3mock`](https://hub.docker.com/r/adobe/s3mock) instead (digest-pinned); the
    check name is kept as-is so it still matches the required status check above.
    `docker-compose.live.yml` (local dev stack) still points at the dead MinIO image and
    needs the same swap — tracked as a follow-up, not done in this change.

## Pinned install tools (Scorecard Pinned-Dependencies)

GitHub Actions steps are SHA-pinned (#167). CLI tools installed inside jobs are
hash-pinned (pip `--require-hashes`) or checksummed (release tarballs):

| Tool | Where | Pin style |
|------|-------|-----------|
| gitleaks | `security-scan.yml` | version + sha256 of linux_x64 tarball |
| actionlint | `security-scan.yml` | `go install …@v1.7.7` |
| zizmor / pip-licenses | `security-scan.yml` | `.github/ci-requirements/*.txt` + `--require-hashes` |
| go-licenses | `security-scan.yml` | `go install github.com/google/go-licenses/v2@v2.0.1` |
| govulncheck | `ci.yml` | `go install …@v1.7.0` |
| dco-check / pip-audit / build / twine | `ci.yml` / `release.yml` | `.github/ci-requirements/*.txt` + `--require-hashes` |
| syft | `release.yml` | version + sha256 of linux_amd64 tarball |
| pip itself | all workflows | `.github/ci-requirements/pip.txt` + `--require-hashes` |
| project deps (`dev`, `postgres`, `s3` extras) | `ci.yml` | `.github/ci-requirements/project-dev.txt` + `--require-hashes`, then `pip install --no-deps -e .` |
| project runtime deps (`postgres`, `s3` extras) | `security-scan.yml` | `.github/ci-requirements/project-runtime.txt` + `--require-hashes`, then `pip install --no-deps -e .` |

Regenerate notes: [`.github/ci-requirements/README.md`](../.github/ci-requirements/README.md).

### Project dependency locks

CI installs the project's dependencies from hashed locks, then the package
itself with `pip install --no-deps -e .`, so nothing in the tree resolves at
install time (#197). The locks are universal (Python 3.11+, any platform), so
the 3.11 and 3.12 jobs share them.

When you change dependencies in `pyproject.toml`, or pip-audit flags a locked
version, regenerate the locks with the commands in
[`.github/ci-requirements/README.md`](../.github/ci-requirements/README.md).

Track remaining Scorecard work under
[OpenSSF security bar](https://github.com/Coder-s-OG-s/Trajectory-IR/milestone/10)
(#197 and follow-ons).

## Package load fuzzing

`FuzzLoadPackage` (`go/trajir/tir/load_fuzz_test.go`) passes arbitrary bytes
to `tir.LoadReader`. That is zip open, member names, the size limits, and
manifest / node JSON. An error returns a nil package. A loaded package stays
inside `MaxNodes`, `MaxSeals`, and `MaxArtifacts`. Node tenant ids agree with
each other and with a non-empty manifest tenant. A thin package has no
embedded artifact bytes. A fat package has the bytes named in its artifact
manifest.

Checked-in seeds are `go/trajir/tir/testdata/fuzz-seeds/`. Plain `go test`
reads those files. It does not open SQLite or export a package for this
target. `thin-decision.tir` has a decision seal, `fat-cas.tir` has an
`artifacts/cas/` member, and `signed-thin.tir` has `SIGNATURE`.

Job `Go fuzz (tir)` runs the target for 30s on pull requests and on `main`.
It is not a required status check. Plain `go test` still runs the seeds, so
the `Go` job covers them. If the fuzz step fails, the job uploads
`go/trajir/tir/testdata/fuzz/` (the crasher corpus). A failure that wrote
no file there does not fail the upload.

```bash
cd go
go test ./trajir/tir -run=FuzzLoadPackage -fuzz=FuzzLoadPackage -fuzztime=30s
```

Scorecard counts `func FuzzLoadPackage(f *testing.F)` in a `*_test.go` file
when Go is one of the larger languages, and it also counts an OSS-Fuzz
project or `.clusterfuzzlite/Dockerfile`. OSS-Fuzz enrollment is separate.
Atheris is not in CI.

## Follow-up backlog (issues under Phase CI/CD harden)

1. ~~**SHA-pin GitHub Actions**~~ — done (#167): digests + version comments in workflows
2. ~~**Require** gitleaks + actionlint on `main`~~ — done (#168)
3. ~~**SLSA provenance** / cosign sign release artifacts~~ — done (#373): `release.yml` signs build provenance with Sigstore through GitHub OIDC (`actions/attest-build-provenance`, no cosign key) and attaches `trajectory_ir-<tag>.sigstore.json`. Consumer steps: [SECURITY.md §3G](../SECURITY.md#g-verifying-release-artifacts)
4. **Fork PR approval** settings: require approval for first-time contributors (org setting)
5. **zizmor fail-closed** after reviewing residual findings. Every `actions/checkout` step sets
   `persist-credentials: false`, so the job token is not left in `.git/config` for later steps
   or uploaded artifacts to read (zizmor `artipacked`). The release build runs `setup-go` with
   `cache: false` (zizmor `cache-poisoning`). What remains is the three `pull_request_target`
   / `workflow_run` labeler workflows (`dangerous-triggers`)
6. ~~**Pin workflow CLI installs**~~ — done in PR #400: hashed ci-requirements + tarball checksums (follow-ups in #197)
7. **`docker-compose.live.yml`**: swap dead `quay.io/minio/minio` for `adobe/s3mock` (same
   root cause as the CI job above; local dev live-integration stack is currently broken)

Active OpenSSF work tracks under milestone
[OpenSSF security bar](https://github.com/Coder-s-OG-s/Trajectory-IR/milestone/10).
Project Security Insights metadata: root [`SECURITY_INSIGHTS.yml`](../SECURITY_INSIGHTS.yml).

## Untrusted input in workflows

Reviewed against OSPS Baseline `OSPS-BR-01` (#372): CI must validate inputs
and branch names before it uses them.

- No workflow takes `workflow_dispatch` inputs, and none uses a branch name
  (`github.head_ref`) in a command, path or script.
- Values from events reach `run:` steps only through `env:`, never by
  expanding `${{ }}` inside the script. (The one `${{ }}` in a `run:` step is
  `env.PYTHON_COV_FAIL_UNDER`, a constant set in `ci.yml`.) The release tag goes through `env:`
  and the PyPI job checks it against `^[0-9]+\.[0-9]+\.[0-9]+$` before it uses it.
- Event fields used in expressions are PR numbers, booleans, review states and
  author associations, for concurrency groups and `if:` conditions.

Three labeler workflows run with a write token on events a fork can start.
zizmor reports each as `dangerous-triggers`. They carry a
`# zizmor: ignore[dangerous-triggers]` comment after this review:

| Workflow | Trigger | Why it is safe |
|----------|---------|----------------|
| `pr-needs-review-label.yml` | `pull_request_target` | Checks out nothing and runs no PR code. Reads only the PR number and draft flag. |
| `pr-conflict-labeler.yml` | `pull_request_target` | Checks out nothing and runs no PR code. Reads the PR number and asks the API for mergeability. |
| `pr-approval-label-apply.yml` | `workflow_run` | Checks out nothing and runs no PR code. A fork can choose the PR number in the run name, so the script looks the PR up through the API and labels it only if it is open and has an approval from an `OWNER`, `MEMBER` or `COLLABORATOR`. |

A change to one of these files that checks out the PR, runs its code, or
passes an event field into a script needs a new review, and the ignore comment
should come out until it has one.

## Scorecard blockers

Live score and per-check results:
[Scorecard viewer](https://scorecard.dev/viewer/?uri=github.com/Coder-s-OG-s/Trajectory-IR).
Scorecard weights checks by risk, so the aggregate is not a plain average of the checks below.

What still holds these checks back:

| Check | Blocker |
|-------|---------|
| Pinned-Dependencies | Actions, CLI tools, pip, and project deps are pinned (#197). `scorecard --local=.` (v5.7.0) on `main` at `86f0a22` reports 10: "all dependencies are pinned". |
| Code-Review | Score 6 (7 of 11 approved changesets). Needs a higher share of approved reviews on recent changesets. |
| CII-Best-Practices | Passing badge. Silver and Gold are the next levels. |
| Branch-Protection | Admins are exempt, approving reviews are not required, code owner review is not required, last-push approval is off. |
| Contributors | One organization: elitefolks. |
| Signed-Releases | `v0.4.0` carries a Sigstore bundle and SLSA provenance (#373). `v0.2.1`, `v0.2.2`, and `v0.3.0` have neither, and a workflow edit does not change published releases. |
| Packaging | Not scored. `release.yml` uploads a GitHub Release. Scorecard looks for a registry publish: PyPI, npm, GoReleaser, `docker push`, or `cargo publish` (#378). |

## References

- [CNCF: Securing GitHub Actions CI dependencies (recipe card)](https://www.cncf.io/blog/2026/05/04/securing-github-actions-ci-dependencies-recipe-card/)
- [CNCF: Securing CI/CD for OSS — access control (Cilium series)](https://www.cncf.io/blog/2026/06/04/securing-ci-cd-for-an-open-source-project-controlling-who-runs-what/)
- [CNCF TAG Security — Software Supply Chain Best Practices](https://tag-security.cncf.io/community/working-groups/supply-chain-security/supply-chain-security-paper/sscsp/)
- [OpenSSF Scorecard](https://scorecard.dev/)
