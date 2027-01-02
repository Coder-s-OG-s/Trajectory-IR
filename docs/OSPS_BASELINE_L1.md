# OpenSSF OSPS Baseline Level 1 evidence

Tracking issue: [#372](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/372).
Criteria: [OSPS Baseline 2026-08-28, Level 1](https://baseline.openssf.org/versions/2026-08-28#level-1).
Badge: [Best Practices project 14075](https://www.bestpractices.dev/en/projects/14075/baseline-1).

Evidence snapshot: [main at `ef9837a`](https://github.com/Coder-s-OG-s/Trajectory-IR/commit/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8), 1 January 2027; release [v0.4.1](https://github.com/Coder-s-OG-s/Trajectory-IR/releases/tag/v0.4.1).

## Scope and status

This is an evidence checklist, not a certification. It covers the primary SDK
repository and the v0.4.1 distribution. The owners must confirm whether other
repositories and releases fall within the badge scope. The badge API reported
0% recorded and no achievement date on 1 January; this does not mean every
control is absent.

- **Supported:** public evidence supports the criterion in the reviewed scope;
  owner review and any required scope expansion remain outstanding.
- **Verify:** evidence exists but requires additional owner verification.
- **Follow-up:** an unresolved control or scope decision remains.

## Evidence matrix

| Control | Status | Evidence and remaining action |
| --- | --- | --- |
| OSPS-AC-01.01 | Verify | [Governance][governance] explains roles; an owner must confirm enforced MFA for sensitive resources. |
| OSPS-AC-02.01 | Verify | [Maintainers][maintainers] and governance establish roles; confirm default/manual collaborator permission assignment. |
| OSPS-AC-03.01 | Follow-up | [Main branch API][branch] and [protection policy][protection] show protection; confirm PR-only enforcement for every role, including permitted exceptions. |
| OSPS-AC-03.02 | Verify | [Protection policy][protection] specifies deletion prevention; owner must verify effective settings. No deletion test. |
| OSPS-BR-01.01 | Verify | [CI][ci] and [security scan][scan] provide evidence; [PR #661](https://github.com/Coder-s-OG-s/Trajectory-IR/pull/661) is an open review of privileged workflow metadata handling, not merged evidence. Confirm full workflow scope. |
| OSPS-BR-01.03 | Verify | [CI][ci] and [release workflow][release-workflow] declare scoped permissions; confirm effective isolation of untrusted builds from privileged credentials and assets. |
| OSPS-BR-03.01 | Supported | [README][readme] and [Security Insights][insights] list HTTPS project channels; confirm the complete official channel inventory. |
| OSPS-BR-03.02 | Supported | [GitHub Releases](https://github.com/Coder-s-OG-s/Trajectory-IR/releases) and [PyPI](https://pypi.org/project/trajectory-ir/) use authenticated HTTPS; [security policy][security] documents provenance verification. |
| OSPS-BR-07.01 | Verify | [Ignore rules][ignore] and [security scan][scan] reduce accidental commits; confirm push protection or an equivalent preventive mechanism and its scope. |
| OSPS-DO-01.01 | Supported | [Go quickstart][go-start], [Python quickstart][python-start] and [user guide][users] document basic functionality. |
| OSPS-DO-02.01 | Supported | [Bug report form][bug] and [contribution guide][contributing] describe ordinary defect reporting; [security policy][security] provides private reporting. |
| OSPS-GV-02.01 | Supported | Public [discussions](https://github.com/Coder-s-OG-s/Trajectory-IR/discussions) and [issues](https://github.com/Coder-s-OG-s/Trajectory-IR/issues) provide channels for proposals and usage obstacles. |
| OSPS-GV-03.01 | Supported | [Contribution guide][contributing] and [AI policy][ai] cover assignment, DCO, tests, review and disclosure. |
| OSPS-LE-02.01 | Supported | [Root license][license] is Apache-2.0, an [OSI-approved license](https://opensource.org/license/apache-2-0). Confirm additional in-scope sources. |
| OSPS-LE-02.02 | Supported | [Python manifest][python-deps], [release packaging][packaging] and v0.4.1 archive checks (below) support approved release licensing. |
| OSPS-LE-03.01 | Supported | [Root LICENSE][license] covers the primary source repository; confirm license documentation in other in-scope repositories. |
| OSPS-LE-03.02 | Supported | Eight v0.4.1 software archives contained the same Apache-2.0 license as the reviewed source. See earlier archive check scope below. |
| OSPS-QA-01.01 | Supported | [Canonical repository](https://github.com/Coder-s-OG-s/Trajectory-IR) can be read by anonymous Git checkout. |
| OSPS-QA-01.02 | Supported | [Main history](https://github.com/Coder-s-OG-s/Trajectory-IR/commits/main/) exposes authors and timestamps; 472 commits reachable from the reviewed snapshot. Not proof of historical immutability. |
| OSPS-QA-02.01 | Supported | [Go module manifest][go-deps], [Python manifest][python-deps] and [website dependencies][website-deps] list language dependencies; extend to other in-scope repositories if applicable. |
| OSPS-QA-04.01 | Follow-up | [Security Insights][insights] lists the primary SDK. Owners should confirm whether [documentation portal](https://github.com/Coder-s-OG-s/Trajectory_IR-website) and [CLI/MCP packaging](https://github.com/Coder-s-OG-s/trajirctl) belong in the official repository inventory. |
| OSPS-QA-05.01 | Supported | Current tree contains no recognized executable magic prefixes (502 tracked paths checked). [Ignore rules][ignore] and [release packaging][packaging] support separation of build outputs. Historical/all-ref blobs not exhaustively inspected. |
| OSPS-QA-05.02 | Supported | Four PNGs and six inspectable `.tir` ZIP fixtures are the ten non-UTF-8 tracked files in the current tree. JSON/NDJSON/signature documents were parsed without extraction; not a signature-validity test. |
| OSPS-VM-02.01 | Supported | [Security policy][security] publishes private advisory and backup security contacts. |

Summary: 16 supported in reviewed scope, 6 verify, 2 follow-up. No N/A or
badge pass is claimed without owner agreement.

## Review and follow-up

- Agree project/release scope and document any additional repositories.
- Verify the operational access, CI isolation and secret-prevention controls
  using owner-approved evidence; do not publish credentials or private settings.
- Coordinate with #661 rather than duplicating its workflow changes.
- Resolve outstanding controls or record justified N/A decisions. A project
  owner records accepted dispositions in the badge; this document does not
  automatically change badge status. Keep #372 open until its acceptance
  criteria are satisfied.

## Reproducing the public evidence

At the cited snapshot, `git ls-files` and `git rev-list --count HEAD` return
502 paths and 472 reachable commits. A read-only local inventory checked common
ELF, PE/MZ, Mach-O, Java class/fat binary and WebAssembly magic prefixes;
none matched. UTF-8 decoding identified four PNGs and six `.tir` files. The
latter opened as ZIP files; JSON/NDJSON and SIGNATURE content parsed, and any
embedded CAS object matched its SHA-256 path. This checks inspectability, not
artifact authenticity or every historical Git object.

On 27 December, a separate read-only review checked eight v0.4.1 software
archives against the published GitHub SHA-256 digests and root license (ignoring
line-ending differences). It covered the wheel, sdist and six platform CLI
archives. The 1 January release API still reports v0.4.1 as latest. The earlier
archive checks were not rerun; provenance verification and other releases
remain outside that evidence scope.

[governance]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/GOVERNANCE.md
[maintainers]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/MAINTAINERS.md
[branch]: https://api.github.com/repos/Coder-s-OG-s/Trajectory-IR/branches/main
[protection]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/docs/maintainer-branch-protection.md
[ci]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/.github/workflows/ci.yml
[scan]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/.github/workflows/security-scan.yml
[release-workflow]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/.github/workflows/release.yml
[readme]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/README.md
[insights]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/SECURITY_INSIGHTS.yml
[security]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/SECURITY.md
[ignore]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/.gitignore
[go-start]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/go/QUICKSTART.md
[python-start]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/QUICKSTART.md
[users]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/USERS.md
[bug]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/.github/ISSUE_TEMPLATE/bug_report.yml
[contributing]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/CONTRIBUTING.md
[ai]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/AI_POLICY.md
[license]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/LICENSE
[python-deps]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/pyproject.toml
[packaging]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/scripts/release_binaries.sh
[go-deps]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/go/go.mod
[website-deps]: https://github.com/Coder-s-OG-s/Trajectory-IR/blob/ef9837af6f5dd1e48e2c937d4c29611d3c8862b8/website/requirements.txt
