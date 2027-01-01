# Security Policy for Trajectory IR

Trajectory IR acts as the durable semantic and execution layer for autonomous AI agents. A compromise in this layer could lead to unauthorized tool execution, state manipulation, or the leakage of sensitive data (like PII or secrets). 

This policy is tightly integrated with our [Infrastructure Design](infrastructure.md), [Contributing Guidelines](CONTRIBUTING.md), [AI Usage Policy](AI_POLICY.md), and [Code of Conduct](CODE_OF_CONDUCT.md).

Machine-readable OpenSSF Security Insights for this repository live in
[`SECURITY_INSIGHTS.yml`](SECURITY_INSIGHTS.yml) (contacts, vulnerability
reporting acceptance, license, and CI security tooling). Keep that file in
sync when this policy changes.

## 1. Supported Versions

Trajectory IR ships **0.4.x** (Go primary, Python reference). Older releases
remain available; see the support table below for their security support status.

| Version | Supported          | Notes |
| ------- | ------------------ | ----- |
| v0.4.x  | :white_check_mark: | Current (Go primary, Python reference) |
| v0.3.x  | :warning:          | Security fixes only if maintainers agree; prefer upgrade |
| v0.2.x  | :warning:          | Security fixes only if maintainers agree; prefer upgrade |
| v0.1.x  | :warning:          | Security fixes only if maintainers agree; prefer upgrade |
| < v0.1  | :x:                | Historical prototypes |

## 2. Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

To adhere to cloud-native security standards (CNCF TAG Security best practices), we enforce coordinated vulnerability disclosure:
1. **Primary Secure Channel (GitHub Private Advisories)**: Please use the repository's native **Private Vulnerability Reporting** feature. Navigate to the repository's **Security** tab, click **Advisories**, and select **Report a vulnerability**. This allows secure, confidential communication directly with core maintainers and creation of a private staging patch before public disclosure.
2. **Secondary Backup Channel**: If you encounter issues accessing GitHub Private Advisories, please contact the lead maintainers directly via email at `siddharthagithub0007@gmail.com` or `ayushpatel2731@gmail.com`.

We will acknowledge receipt of your vulnerability report within 48 hours. Please adhere to the [Code of Conduct](CODE_OF_CONDUCT.md) during this process—public zero-day drops or harassment of maintainers over patches are strict violations of our community standards.

## 3. Scope of Security Concerns (Architecture Specific)

Based on the [Infrastructure Blueprint](infrastructure.md) and [Master Spec](docs/MASTER_SPECIFICATION.md), we are actively monitoring for vulnerabilities in the following planes:

### A. Execution & Tool Safety Plane
- **Safety Boundary Bypasses**: Exploits that trick the system into classifying a `NON_IDEMPOTENT_WRITE` tool as `PURE` or `READ_ONLY`, bypassing the Fail-Closed default.
- **Block-and-Gate Evasion**: Flaws that allow an interrupted non-idempotent tool to automatically retry without explicit human/policy resolution.
- **Backend Injection**: Any flaw in `pkg/trajectory_ir/drivers/durable_backend/dbos/` that allows arbitrary code execution outside of the locked DBOS/Restate step wrapper context.

### B. State & Durability Plane
- **Seal Tampering**: Vulnerabilities allowing a node payload to be mutated without breaking the RFC 8785 (JCS) + SHA256 identity hashing.
- **Cache Poisoning (`k8s-fluid` profile)**: Exploits where a stale or poisoned Fluid Dataset FUSE mount can trick the runtime into bypassing the direct S3/MinIO CAS hash-verification fallback.

### C. Data & Export Plane (`.tir` Packages)
- **Sensitive Data Leakage**: Flaws where secret-like fields or thoughts leak during a `redacted` `.tir` package export.
- **Package resource exhaustion**: Zip bombs / oversized members must be rejected by load limits (`TirLimitError`).
- **Unverified import**: `import_tir` always verifies; `load_tir(verify=False)` is disabled. Inspection without verification requires explicit `load_tir_unverified()` (Python) or `LoadUnverified()` (Go), gated behind `TRAJIR_ALLOW_UNVERIFIED=1`. When allowed, a runtime warning is emitted and the call is logged at WARNING level. Unverified loads must never write to a durable NodeLog.
- **Integrity vs provenance**: Node hash verification proves content integrity, not publisher authenticity. Optional package signatures (`trajir-pkg-sig-v1`, Ed25519) prove publisher authenticity when a `SIGNATURE` member is present; unsigned packages remain valid by default.

### D. Execution concurrency
- **Block-and-gate races**: Claiming a `TOOL_CALL` slot must be atomic so concurrent workers cannot double-run a `NON_IDEMPOTENT_WRITE` tool (R02).

### E. Implemented vs planned (be honest)
| Control | Status |
| ------- | ------ |
| Fail-closed MCP effect mapping | Implemented |
| Atomic TOOL_CALL claim (gate) | Implemented |
| `.tir` size / path safety limits | Implemented |
| Redacted export (secret-like keys/values + thoughts) | Implemented (basic, keyword/pattern heuristic — not a secret scanner; still review before external sharing) |
| Package digital signatures (`trajir-pkg-sig-v1`) | Implemented (optional; verify on load when present) |
| Full multi-tenant SaaS isolation | Not a product surface yet; tenant_id filter on list/export exists |
| Fluid / k8s cache poisoning controls | Design only (future profile) |

### F. Continuous dependency scanning
- **Go**: `govulncheck ./...` runs in the CI `Go` job.
- **Python**: `pip-audit --skip-editable` runs in the CI job **Security (pip-audit)**. Locally: `RUN_PIP_AUDIT=1 pytest test/unit/test_pip_audit.py -q` in a clean venv after `pip install -e ".[dev]"`.

### G. Verifying release artifacts
Tag releases are built by [`release.yml`](.github/workflows/release.yml). It signs
build provenance keylessly with Sigstore through GitHub OIDC
(`actions/attest-build-provenance`), so there is no long-lived signing key to
leak or rotate. Each attestation is a SLSA build provenance statement
(`https://slsa.dev/provenance/v1`) that names the repository, workflow and tag
that built the file. One bundle covers the wheel, the sdist and the SBOMs, and it
is attached to the release as `trajectory_ir-<tag>.sigstore.json`. When a release
includes `trajir` Go archives, they are attested too, and their bundle is attached
as `trajir-<tag>.sigstore.json` (see [docs/AGENT_PLUGINS.md](docs/AGENT_PLUGINS.md)).
Each bundle also ships as `<name>.intoto.jsonl`: the same signed DSSE envelope
(the in-toto statement plus its signature) on one line, without the certificate
and transparency log entry. Use the `.sigstore.json` file with `gh attestation verify`.

Download the file from the [releases page](https://github.com/Coder-s-OG-s/Trajectory-IR/releases)
and check it with the GitHub CLI:

```bash
gh attestation verify trajectory_ir-<version>-py3-none-any.whl \
  --repo Coder-s-OG-s/Trajectory-IR \
  --signer-workflow Coder-s-OG-s/Trajectory-IR/.github/workflows/release.yml
```

Pass `--source-ref refs/tags/v<version>` to also require the release tag. To check
against the bundle you downloaded from the same release instead of fetching the
attestation from GitHub:

```bash
gh attestation verify trajectory_ir-<version>.tar.gz \
  --bundle trajectory_ir-v<version>.sigstore.json \
  --repo Coder-s-OG-s/Trajectory-IR \
  --signer-workflow Coder-s-OG-s/Trajectory-IR/.github/workflows/release.yml
```

A pass means the file's digest is in a provenance statement signed for that
workflow in this repository. It does not mean the code is free of defects, and it
is separate from `.tir` package signatures (`trajir-pkg-sig-v1`, section C).
`v0.4.0` is the first signed release. `v0.2.1`, `v0.2.2` and `v0.3.0` predate
signing and have no attestation. Releases after `v0.4.0` also carry the
`.intoto.jsonl` files and the `trajir` bundle.

## 4. Security Accountability for Contributors

As defined in our [Contributing Guidelines](CONTRIBUTING.md):
1. **AI Generation Liability**: If you use AI coding assistants (Antigravity IDE, Claude Code, Everything Claude Code [ECC]) to draft PRs, **you, the human contributor, are 100% accountable** for any security flaws they introduce. AI agents have zero built-in trust regarding security boundaries. See [AI_POLICY.md](AI_POLICY.md) for the full policy, rules, and enforcement (progressive warnings, permanent ban).

**2. Mandatory Security Reviews (Procedural Governance Gate):** Any pull request that modifies files in the following directories is automatically flagged for maximum scrutiny:

- `pkg/trajectory_ir/effects/` (tool safety mapping)
- `pkg/trajectory_ir/resume/` (block-and-gate semantics)
- `go/trajir/effects/` (tool safety mapping)
- `go/trajir/resume/` (block-and-gate semantics)

Such pull requests require verification by the **Security-Review Agent** and explicit manual sign-off from a human core maintainer prior to merge.

Thank you for helping keep Trajectory IR safe and verifiable!
