# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `trajir import <pack.tir> --work-dir DIR` checks a package like `trajir verify` and
  adds its nodes to `nodes.sqlite` in that directory (#745)

### Fixed

- Go NodeLog (SQLite and Postgres): calls after `Close` return `ErrClosed` instead of
  panicking, and `ListNodes` / `ListStepNodes` reject an empty tenant id (#714)

## [0.4.1] - 2026-12-25

### Added

- `trajir record stop`, `start` and `status` pause and resume recording between
  sessions, for the user or for one project with `--target`. A session that is
  already running keeps the mode it started with. See `docs/AGENT_PLUGINS.md`
  (#638).
- `SECURITY.md` section G: how to verify a release with `gh attestation verify`
  (wheel, sdist, SBOMs, and the attached `.sigstore.json` bundle). `docs/RELEASE.md`
  lists the SBOM and provenance steps the release workflow runs (#373).
- Releases attach `<name>.intoto.jsonl` (the signed SLSA provenance envelope)
  next to each `.sigstore.json` bundle, and the `trajir` binaries now get their
  own `trajir-<tag>.sigstore.json` bundle. Scorecard Signed-Releases counts
  provenance only under `.intoto.jsonl` (#376).

### Changed

- The PyPI page is `pkg/README.md`, a short page for the Python package. The
  relative links and images in the root README do not work on PyPI (#533).
- GitHub releases are immutable from this version on. The files and the tag
  cannot change after publishing (#656).
- Go builds use toolchain 1.26.12 and `golang.org/x/net` v0.64.0, which fix
  GO-2026-7049, GO-2026-7051 and GO-2026-7052 (#647).
- The reader version is `0.4.1`, the same as the package version. Writers still
  store `min_runtime` `0.1.0`, so `0.4.0` can read packages from this version.

### Fixed

- The MCP tools no longer fail when `TRAJIR_MCP_ROOT` is not set but the
  workspace is known. The server uses `CLAUDE_PROJECT_DIR`, or the single
  workspace folder the client reports, and still refuses to run without one.
  The Claude Code plugin now sets the root as well (#616, #627).
- Gemini CLI and Copilot CLI send no tool call id, so with a project and a user
  install both on, one call was sealed and recorded twice. It is recorded once
  now (#617).
- The Restate dev memo rejects step arguments that are not JSON, so a later
  pass cannot reuse a result because `str()` of another argument matched.
  A tuple is not an array, so it is rejected too. The in-process map keeps
  at most 10000 results and drops the least recently used (#572).
- `scripts/release_binaries.sh` accepts a relative out dir, which is how
  `release.yml` calls it. The Windows zip step failed on that path, so the
  `v0.4.0` release has no `trajir` binaries.

## [0.4.0] - 2026-11-27

### Added

- Agent plugins: every tool call of Claude Code, Codex, Gemini CLI, Cursor and
  Copilot CLI is sealed before it runs and recorded after, one trajectory per
  session. Claude Code installs a plugin from this repo's marketplace. The
  others use `trajir install <agent>`. See `docs/AGENT_PLUGINS.md` (#610).
- Grok CLI: the `trajectory-ir-grok` plugin seals each tool call before it runs
  and records the result. `trajir install grok` writes the same hooks into the
  project. `run_terminal_command` stays an open-world tool. See
  `docs/AGENT_PLUGINS.md`.
- `go/trajir/hosthook`, the Go port of `integrations/hosthook/session.py`.
  A conformance test checks both write the same node ids (#594, #595).
- `trajir` subcommands `hook`, `install`, `runs`, `export`, `console` and
  `mcp`. `trajir-mcp` and `trajir-console` still work (#596, #598, #606).
- Hook runs go to the dashboard by default (`~/.trajir/console-data`,
  `TRAJIR_CONSOLE_SINK=off` to stop). `trajir verify` and `trajir export` now
  report to it too, and run cards show which agent recorded them (#611, #612).
- Tag releases attach `trajir` for linux, macOS and Windows on amd64 and arm64
  with `SHA256SUMS` and provenance (#603).
- `NodeLog.ListStepNodes` and `NodeLog.ListTrajectories` in Go.

### Removed

- `load_projector_policy_from_env` had no callers. A policy file still loads
  through `load_projector_policy`.
- `console_sink_configured` had no callers. Console events still follow
  `TRAJIR_CONSOLE_SINK`.
- **BREAKING:** Go `Trajectory.Backend` is removed. Nothing in this repo
  called it, but it was exported in v0.3.0, so code that calls it no longer
  compiles. If you need the backend, create it yourself and pass it in
  `client.Options.Backend`. `Trajectory.Log` is unchanged. The next release with this change is
  0.4.0, not a 0.3.x patch.
- The empty `trajectory_ir.drivers.sqlite` package is gone. The SQLite log
  remains `trajectory_ir.runtime.log`.

### Changed

- Go `trajir/log` no longer imports `trajir/postgres`, so a SQLite only
  build does not link `pgx`. The slot errors now live in the new
  dependency free `trajir/logerr`; `log.ErrSlotConflict`,
  `postgres.ErrSlotConflict` and the `ErrNotStored` pair are the same values
  as before, so `errors.Is` checks are unchanged (#536).

### Added

- `USERS.md` is the setup and use guide. It covers the clone, the project
  attach, Claude hooks, MCP, the local console, LangGraph, ADK, SQLite,
  and optional Postgres and S3.
- The console Locked decisions tab reads `summary.seals` from the server.
  Each row keeps the node id, step, hash, and tool names from the seal
  event. A failed check stays failed and shows the error string. A run
  that has steps and no seals says so (#395).

### Fixed

- `.tir` import writes the package nodes in one database transaction.
  If a node conflicts, the import rolls back and the log stays as it was.
  Two different payloads for one slot in that batch raise
  `SlotConflictError` on both Python logs, including when the second row
  is only in the same batch. This covers the Go SQLite log and both
  Python logs (#534).
- `trajectory_export_tir` treats `dest` as a path relative to `work_dir`.
  The tool description says so and gives `out.tir` as the example. A dest
  that repeats `work_dir`, such as `sub/agent/out.tir` when `work_dir` is
  `sub/agent`, is rejected and the error says to pass `out.tir`. When dest
  is exactly the work_dir path, the example is `out.tir` as well, so the
  caller is not told to retry the same path. A missing parent directory
  inside `work_dir` is created. A longer name such as `sub/agent-extra`
  is left alone (#535).
- A plan whose `tool_calls` cannot run is rejected before `DECISION` is
  appended, and the infer memo does not keep that plan. Missing
  `tool_calls`, a non-list, a call with no name, args that are not an
  object, and an unknown tool all leave the step with `PROJECT_CONTEXT`
  only, so a later call can infer again. Python DBOS still replays a
  recorded step error on the same workflow id, as it does for an unsafe
  plan (#568).
- `list_nodes` takes `limit` and `offset`. Go `ListNodesPage` does the same.
  Export writes `nodes.ndjson` one line at a time. The Python member is
  opened with zip64 so a file over 2 GiB can finish. Projection remembers
  `rfc8785_bytes` for a sha256 node id. Resume checks that a trajectory
  has a row, world snapshot reads that step's `DECISION`, and MCP status
  counts kinds in SQL (#517).
- Readers reject a `COMPAT.json` `min_runtime` newer than `0.4.0`.
  When the field is present it must be `MAJOR.MINOR.PATCH`. Go
  `tir.ErrRuntime` and Python `TirRuntimeError` name both versions.
  `trajir verify` reports `RUNTIME_TOO_OLD`. A package that omits the
  field still loads. Writers still store `0.1.0`, which is older than
  this reader, so current packages load (#563).
- `.tir` readers now check `package_format` (spec 1.12, §9). Go `tir.Load`,
  `LoadUnverified` and Python `load_tir`, `load_tir_unverified` fail with
  `tir.ErrFormat` / `TirFormatError` when `manifest.json` or `COMPAT.json` is
  missing it, the two differ, it is not `MAJOR.MINOR`, or the major is not
  `0`. `trajir verify` reports this as `UNSUPPORTED_FORMAT`. Before, a package
  claiming any format loaded and could verify OK. Every package written by
  0.1.0 through 0.4.0 has `0.1` in both files and still loads (#563).
- LangGraph `TrajIRToolGuard.run_sealed` records a tool that raises as
  `ABORT` with reason `HOST_REPORTED_FAILURE`, the tool name and the error
  text, matching the Claude hook path, then raises the error again. Before,
  the pack had a `TOOL_CALL` with no outcome, no error text, and a
  `COMMIT_STEP`, which read like an unfinished call (#561).
- Go `durable.Step` and `nodes.PayloadHash` strictly reject all JSON
  integer literals outside `-(2^53-1) .. 2^53-1` (including exact floats
  such as `2^53`, `2^54`, and `2^60`), matching Python RFC 8785 across cold
  and replayed runs, while preserving `.0` when marshaling large whole
  `float64`/`float32` values so valid floats (e.g. `1e18`) still round-trip.
  A `MarshalJSON` method is checked from the bytes it returns, same as
  `json.RawMessage`. An existing `.tir` or log row that stored a whole
  float above `2^53-1` as an integer token, with no `.0`, now fails
  verification.
- Go `PayloadHash` also rejects a `uintptr` outside the safe range, and a
  `json:",string"` field whose type has `MarshalJSON`, since `encoding/json`
  writes the method's bytes there instead of a string. A nil
  `json.RawMessage` hashes as `null`. A gated tool that returns a struct
  with an unsafe integer field stores an `integer_domain` row (#511).
- Go `durable.Step` reads the memo back after `Save` and returns that
  value, so a caller that lost the insert does not keep a different
  object. An integer that does not fit in a float64 keeps its digits.
  `RunStep` rejects a plan `PayloadHash` cannot seal before that plan is
  memoized, so a later resume can call the model again. A memo that
  already stored one of those integers used to replay as the rounded
  float. It now returns the safe-integer error instead of sealing the
  rounded plan (#507).

## [0.3.0] - 2026-11-03

### Added

- `scripts/install_claude.ps1` and `scripts/install_claude.sh` take a target
  directory. Hooks and MCP config land in that project. The hook command is
  `integrations/attach/launch_hook.py` with `TRAJIR_IDENTITY_FILE`. The user
  profile is not edited. The same step writes Cursor, VS Code, Gemini CLI,
  and Codex project config, plus `.trajir` snippets for LangGraph and ADK.
  Those MCP entries do not seal the host's own tools. The snippets do not
  import those libraries until a function is called. This command is not a
  tagged release.
- Claude PreToolUse still exits 0 on the first seal. The hook command
  carries the owner word `project`. The same owner asking again while
  that call is still pending exits 2 for `NON_IDEMPOTENT_WRITE` and for
  a row with no effect class. That is a crash before PostToolUse. A
  different owner on that pending call exits 0. A second registration
  must use a different owner word. A later PreToolUse after the result
  is recorded exits 2 for `NON_IDEMPOTENT_WRITE` and for a recorded row
  with no effect class. The hook does not call the tool and does not
  start DBOS. PostToolUse still exits 0 when the diary write fails. The
  tool-call row is stored only after the tool has run. If the host denies
  the tool after the seal, the pending row stays. There is no cleanup
  command. A missing `TRAJIR_IDENTITY_FILE` exits 2 and names
  `scripts/install_claude.ps1` or `scripts/install_claude.sh`.
- The installer resolves `--target` before it changes directory, reads an
  identity file only from `TRAJIR_IDENTITY_FILE`, and adds
  `.local-evidence/`, `.claude/settings.local.json`, `.mcp.json`,
  `.cursor/mcp.json`, `.vscode/mcp.json`, `.gemini/settings.json`,
  `.codex/config.toml`, and `.trajir/*.py` to the target `.gitignore`
  when those lines are missing. An existing `.local-evidence` line
  counts. MCP command paths in the project config are absolute on that
  machine.
- The Claude hook launcher only runs `integrations/claude/pre_tool_use.py`,
  `post_tool_use.py`, and `post_tool_use_failure.py` from this install.
  Another path exits 2 on pre, exits 0 on post, and is not executed.
  The install root on `sys.path` is this checkout. `scripts/install_claude.sh`
  uses `.venv/Scripts/python.exe` when that file is present, including when
  Git Bash does not mark it executable. A hook command that names the
  launcher with the other slash form is replaced on the next run. If
  `go/trajir-console.exe` is missing and `go` is not installed, the console
  step names that path.
- The installer starts `trajir-console` on `127.0.0.1:8787` when that
  port is free and waits until the process accepts a connection. The
  data directory is `<target>/.local-evidence/console-data`. It does not
  replace a process that is already listening. If the new process dies,
  the installer exits 1. `--skip-console` skips the start.
- `.github/workflows/docs-site.yml` builds the MkDocs site. The deploy job
  runs on pushes to main. Turning on GitHub Pages for the live site is a
  repository setting after that workflow is on main.
- Article 12 field map in `docs/ARTICLE_12_FIELD_MAP.md` and the one-step
  page `website/docs/one-step.md`. The map names pack fields. It is not a
  compliance claim.
- Seal-derived idempotency keys on every `TOOL_CALL`. Format is
  `hex(sha256(length-prefixed utf-8 fields))` with domain
  `trajir-idempotency-v1`: each field is `uint32be(byte length) || utf-8`,
  in order domain, tenant, trajectory, decimal step, decimal seq.
  The colon form is withdrawn and does not resume onto this hash
  (pre-1.0, no translator). Exposed to the tool body via Go `FnWithMeta` /
  Python `current_idempotency_key()` and `IdempotencyKeyHeader`. Never
  injected into tool args. Hosts must forward the key to the remote API.
  The IR log is not exactly-once.
- `ClassifyTool` / `classify_tool`: known open-world primitives (`bash`,
  `python`, `sql`, browser, …) fail closed even if MCP hints claim read-only.
  Name denylist, not a command AST.
- `ExecTool` / `RunStep` refuse an open-world primitive tagged `PURE`,
  `READ_ONLY`, or `IDEMPOTENT_WRITE` unless `AllowOpenWorldOverride` is set.
- Optional `world_snapshot` on `DECISION`. `CheckWorld` is fail-loud
  `WORLD_DRIFT` when a host-declared snapshot diverges. Empty snapshot is a
  no-op. Not a pause of the physical world.

### Changed

- **BREAKING:** Python `client` and `drivers` are packages under
  `trajectory_ir` (0.3.0). The wheel no longer installs top-level modules
  with those names (#459). Hosts need to update imports:

  `from client.python.trajectory_client import open_trajectory`
  -> `from trajectory_ir.client.python.trajectory_client import open_trajectory`

  `from drivers.durable_backend.dbos.adapter import init_backend`
  -> `from trajectory_ir.drivers.durable_backend.dbos.adapter import init_backend`

  `from drivers.postgres.log import open_postgres_node_log`
  -> `from trajectory_ir.drivers.postgres.log import open_postgres_node_log`

  `from drivers.s3.cas import S3CAS`
  -> `from trajectory_ir.drivers.s3.cas import S3CAS`
- **Docs honesty:** landing README, scope card, master spec §7.2/§7.3/§8.3/§8.4
  now state the actual invariants. Honest resume freezes the plan, not the
  world. Block-and-gate is at-most-one automatic attempt, not "the world still
  only got one deploy." R06 is a demo/CI effect-class gate, not a security
  sandbox. "IR" is a runtime trajectory IR, not LLVM.
- **Spec 1.8:** hashed keys, optional `WORLD_SNAPSHOT`, ExecTool open-world
  enforcement. Colon `trajectory_id:step_n:seq` keys are withdrawn.
- **Docs:** root `README.md` is now a project landing page for users, students,
  and contributors. The normative master specification moved to
  [`docs/MASTER_SPECIFICATION.md`](docs/MASTER_SPECIFICATION.md) (`spec-v0.2-draft`
  content preserved). Contributor and governance links updated accordingly.
- Sandbox error string renamed from `SANDBOX_REJECTS_NON_IDEMPOTENT_WRITE` to
  `SANDBOX_FORBIDDEN` (#347). Callers matching the old substring should update.
- Sandbox mode rejects `AGENT_SPAWN` and `SENSITIVE` effects in addition to
  `NON_IDEMPOTENT_WRITE` (#347).
- Go `RunStep` durable memo keys now include the tenant (`tenant|workflow`),
  so two tenants sharing a backend and a trajectory or workflow id no longer
  read each other's memoized model and tool results (#317). Memos written
  before this change are not found: a step that was in flight during the
  upgrade calls the model again. Gated `NON_IDEMPOTENT_WRITE` tools still
  block on the existing `TOOL_CALL` claim and do not re-run.
- `dbos` is no longer a core Python dependency. Install `trajectory-ir[dbos]`
  for the DBOS backend (default `make_run_step` hooks). The client no longer
  imports DBOS at load time. `open_trajectory` / `resume` start DBOS only when
  the extra is installed; `durable=True` requires it and `durable=False` skips
  it (#451).

### Fixed

- Post-merge fixes to #483 and #484 (#488). `Tool.sensitive` / `Tool.Sensitive`
  marks a tool that touches secrets or PII next to its base class. Resume
  follows the base class, so a sensitive read may re-fetch and a sensitive
  write is gated. Sandbox mode rejects the flag. The bare `SENSITIVE` class
  records no base class, so it is now block-and-gated. A gated call that
  finds its slot claimed checks that the tool name and args match the stored
  `TOOL_CALL` by RFC 8785 hash. A mismatch raises `ToolCallConflict` (a slot
  conflict) instead of returning the old result. Go records and reads the
  `integer_domain` `TOOL_RESULT` on the gated and plain paths, returns
  `UnsafeInteger`, and no longer writes `ABORT` for it. Gated tools take an
  optional resolve hook (`Tool.resolve`, `Tool.Resolve`). It runs only for a
  claimed call with no outcome and no `ABORT`, gets the args and idempotency
  key, and must not start the effect again. A result it returns is recorded as
  the `TOOL_RESULT`. `UNRESOLVED` (Python) or `resolved=false` (Go) blocks
  without writing `ABORT`, and the hook is asked again on the next re-entry.
  A worker that loses the race to record an outcome gets the winner's row back
  instead of a slot conflict. An `ABORT` already at the slot blocks without
  writing a second one. A `TOOL_CALL` already at the slot is checked for the
  same tool and args before an `integer_domain` row is read, on the gated
  and plain paths. The gate reads one slot with `get_node_payload` /
  `GetNodePayload` on the SQLite and Postgres logs instead of decoding the
  whole trajectory.
- Package load rejects a `seals.json` array longer than 100000 entries.
  Go calls that cap `MaxSeals`. Python calls it `MAX_SEALS`. Node and
  artifact caps are unchanged.
- `scripts/install_claude.sh` uses `TRAJIR_PYTHON`, then `.venv/bin/python`,
  then `python3`, then `python`. The installer used to run under a bare
  `python`, which could resolve to the wrong interpreter. The hook command
  stores that interpreter's absolute path.
- Unsigned `.tir` loads reject duplicate zip members (#469). Postgres
  `Append` returns the slot-lookup error (#465). An S3 outage is not
  reported as a missing object (#467). Go memo keys are `tenant|workflow`
  (#471). Id length counts characters (#466). `node_id` checks every
  preimage field (#468).
- Gated tool replay: re-entering a `NON_IDEMPOTENT_WRITE` call whose
  `TOOL_RESULT` is already recorded now returns that result. It used to append
  `ABORT` next to the completed `TOOL_RESULT` and raise `BlockedNeedsGate`.
  A claimed `TOOL_CALL` with no `TOOL_RESULT` still blocks. Python and Go.
- Go `PayloadHash` refuses Go integer values and JSON integer literals
  outside `-(2^53-1) .. 2^53-1`, matching Python rfc8785. Floats still
  hash. SQLite, Postgres, and `.tir` load keep number text with
  `UseNumber`, so a stored integer above that range cannot hash as a
  rounded float (#461).
- A Python plan with an integer outside the RFC 8785 safe range is rejected
  before the durable memo stores a success. On the local memo, the same
  workflow id calls the model again when no `DECISION` exists. DBOS records
  the raised error on that workflow id and does not call the model again. A
  new DBOS workflow id does. A tool result with one of those integers is
  stored as `TOOL_RESULT` `{"error": "integer_domain", "message": "...",
  "result_digest": "<sha256>"}` instead of `{"result": ...}`. Resume raises
  that storage error instead of `BLOCKED_NEEDS_GATE`. Plain tools check that
  stored failure before they run again. A non-object plan is rejected inside
  the infer wrapper, before the durable memo records a success (#463).
- Postgres open paths bound ping and schema setup (default 10s, DSN
  `connect_timeout`, or `TRAJIR_PG_CONNECT_TIMEOUT`). S3 clients set an
  explicit 10s connect timeout and 60s read deadline (#406).
- Go: `ClaimToolCall` (SQLite and Postgres) now returns real insert errors instead of
  reporting "not claimed"; only a unique-slot conflict means another writer won (#458).
  Postgres connection errors from `OpenDSN` have the DSN password scrubbed while
  still unwrapping to the cause. Payload numbers read back by `ListNodes` are
  `json.Number`, so integers above 2^53 survive, and a `payload_json` with trailing
  data is rejected. `OpenTrajectory` refuses a symlinked sqlite file or `-wal` /
  `-shm` / `-journal` sidecar; an explicit `NodesPath` / `MemoPath` still overrides
  `WorkDir` and may live outside it. The console's `/v1/local/reveal` and
  `/v1/local/open-shell` require `Content-Type: application/json` on every request,
  empty body included, and answer 415 otherwise.
- `AGENT_SPAWN` is now block-and-gated on resume like `NON_IDEMPOTENT_WRITE`
  (`requires_block_and_gate` / `RequiresBlockAndGate`), matching spec §7.1.
  `SENSITIVE` is documented as a layered flag with no resume gate of its own;
  redaction stays key- and value-based (#321).

## [0.2.2] - 2026-09-07

### Added

- MCP: in-tree Trajectory IR server (`go/trajir/mcp`, `go/cmd/trajir-mcp`) with
  tools `trajectory_status`, `trajectory_export_tir`, `trajectory_import_tir`,
  `trajectory_verify_signature`; docs in [docs/INTEGRATIONS.md](docs/INTEGRATIONS.md)
  and [integrations/mcp/README.md](integrations/mcp/README.md).
- Conformance R09–R11 for `trajir-pkg-sig-v1` (sign/verify + tamper, unsigned
  strict mode, Go/Python cross verify). Python fixture
  `testdata/sample_signed.tir` is generated by `scripts/gen_tir_fixture.py`.
- Python: `trajir-pkg-sig-v1` `sign_package` / `verify_package`, optional
  `export_tir(..., sign_key=)`, load verifies present `SIGNATURE` (Phase C,
  [#179](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/179)). Matches Go
  golden vectors under `go/trajir/tir/testdata/sig_v1/`. Uses PyNaCl (Apache-2.0).
- Go: `trajir/tir` package signatures — `Sign` / `Verify`, optional
  `ExportOptions.SignKey`, Load verifies present `SIGNATURE` (README §9.1,
  [#177](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/177) / epic
  [#149](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/149)). Golden
  vectors under `go/trajir/tir/testdata/sig_v1/`.
- Spec: package signature scheme **`trajir-pkg-sig-v1`** in README §9.1
  (payload digest, domain-separated Ed25519, file-only `SIGNATURE` member,
  unsigned default).
- Phase CI/CD harden: OpenSSF Scorecard, CodeQL (Go+Python), gitleaks,
  actionlint, zizmor advisory scan, Go race on core packages, CODEOWNERS,
  CycloneDX SBOM on release tags ([docs/CI_HARDENING.md](docs/CI_HARDENING.md)).
- CNCF Sandbox process pack: `MAINTAINERS.md`, `GOVERNANCE.md`, `docs/ROADMAP.md`,
  `ADOPTERS.md`, `docs/SCOPE_AND_NON_GOALS.md` (#172).

### Changed

- README §9.1 / §10: R09–R11 are runnable; Python sign/verify is shipped.
  Sigstore remains Future (Phase D of [#149](https://github.com/Coder-s-OG-s/Trajectory-IR/issues/149)).
- Scope/roadmap docs: Ed25519 package signatures are shipped; Sigstore is
  still Future.
- README project links; SECURITY.md supported versions for 0.2.x (#172).
- Pin GitHub Actions to commit digests with version comments (#167).
- Require `Secret scan (gitleaks)` and `Workflow lint (actionlint)` on `main` (#168).
- Go: extracted generic path-safety helpers (`CanonicalizeDir`,
  `ResolveViaExistingAncestor`, `IsSubpath`, `RequireNonSymlinkLeaf`) out of
  `go/trajir/mcp` into a new `go/trajir/workdir` package. `trajir-mcp`'s
  CWE-73 root-confinement policy is unchanged and now calls the extracted
  package; no external behavior change.

### Fixed

## [0.2.1] - 2026-08-13

Phase 1C harden-and-adopt patch: merge gates on public `main`, live Docker
matrix tooling, and release workflow proof cut.

### Added

- Phase 1C: `docker-compose.live.yml` and `docs/LIVE_INTEGRATION_DOCKER.md` for
  local Postgres + MinIO + Temporal live matrix (#154, #157).
- Phase 1C: maintainer merge policy while protection was blocked (#152, #157).
- Phase 1C: classic branch protection on `main` with required CI checks
  (#146, #158, #163).
- Phase 1C: `scripts/run_live_matrix.sh` / `.ps1` for local live smoke (#160, #164).

### Changed

- Phase 1C status and milestones docs (#155, #161).
- Release process documents tag workflow asset verification (#153, #159).
- Go QUICKSTART demos and live stack links after first-success audit (#156).
- Live compose: drop broken `minio/mc` one-shot; create bucket via Python (#160).

### Fixed

## [0.2.0] - 2026-08-11

Phase 1B: Go is the primary SDK and onboarding path. Python remains the
reference and parity port. Includes Go drivers, adoption demo, CI depth, and
client honesty fixes on top of the 0.1.x line.

### Added

- Spec and process: Go primary for Phase 1B (README, CONTRIBUTING, go/QUICKSTART,
  PHASE_1B_STATUS) (issues #114, #116, #119, #133).
- Go adoption host demo with optional CAS thin package (issue #115).
- Go Postgres NodeLog (`trajir/postgres`) with offline sqlmock unit tests
  (issue #117).
- Go S3 compatible CAS (`ObjectAPI`) and AWS SDK v2 `NewS3StoreFromEnv`
  (issues #118, #134).
- CI: fast vs deep gates, Python↔Go `.tir` golden, Go coverage floor 80%,
  live Go Postgres in Integration (Postgres) (issues #128–#131, #129–#130).
- Milestone process docs (`docs/MILESTONES.md` when present).

### Changed

- Go client `Resume` requires existing NodeLog history (issue #132).
- Go client logs TOOL_CALL / TOOL_RESULT for non gated tools (parity with Python).

### Fixed

- govulncheck clean for pgx and aws-sdk-go-v2 S3 on the Phase 1B path.

## [0.1.1] - 2026-08-07

Patch release after `v0.1.0`: Phase B CI, reliability fixes, adoption docs and
demo, and Go Temporal durable backend wording. No Phase 2 scope expansion.

### Added

- CI Phase B: Integration (Postgres) and Integration (MinIO) jobs with live
  driver tests under `test/integration/` (issue #85, PR #86).
- Maintainer branch protection and free-plan notes expanded in
  `docs/maintainer-branch-protection.md`; richer PyPI package metadata in
  `pyproject.toml` (PR #84).
- Adoption host demo (`examples/adoption_host`) using the public Python client
  with optional filesystem CAS and thin `.tir` export (issue #87, PR #108).
- QUICKSTART / docs end to end walkthrough for Postgres NodeLog, CAS, and thin
  `.tir` (`docs/E2E_POSTGRES_CAS_THIN.md`) (issue #88, PR #109).
- Draft release notes and CHANGELOG prep path for this cut (PR #110).

### Changed

- `build_s3_client_from_env` uses path-style addressing when
  `TRAJIR_S3_ENDPOINT_URL` is set (MinIO/LocalStack) (PR #86).
- Go `trajir/durable` docs label `Memory` and `LocalSQLite` as durable backend
  **test fakes**, not production engines (issue #92 context, PR #102).
- Client SDK `resume()` is a documented reattach: requires existing node log
  history and fails loudly on empty trajectories instead of silently matching
  `open_trajectory` (issue #97, PR #107).
- Projector policy construction always keeps `CONSTRAINT` in
  `always_include_kinds` so policies cannot drop constraints by omission
  (PR #101).
- Master README and Go docs recognize Temporal as the production durable
  execution backend for the Go port alongside DBOS (Python) and Restate
  (optional) (issue #67, PR #112).

### Fixed

- Go effect classifier fails closed on `openWorldHint=true` (parity with Python
  `classify.py`) so open-world tools do not classify as `IDEMPOTENT_WRITE`
  (issue #98, PR #99).
- Client `exec_tool` appends `TOOL_CALL` / `TOOL_RESULT` for non-gated tools
  (PURE / READ_ONLY / IDEMPOTENT_WRITE), not only the block-and-gate path
  (issue #89, PR #100).
- `ensure_artifacts_in_cas` fails closed when a manifest entry is missing
  `content_hash` instead of skipping the row (PR #103).
- `NodeLog` closes its SQLite connection in `__del__` as a best-effort backstop
  for long-running client SDK sessions that never call `close()` (PR #104).
- `export_tir` writes packages atomically (temp file + fsync + `os.replace`) so
  a crash mid-export cannot leave a truncated `.tir` at the destination
  (PR #105).
- Postgres `claim_tool_call` propagates non-conflict errors; only
  `UniqueViolation` returns `False` for a lost race (issue #96, PR #106).

## [0.1.0] - 2026-08-06

First library-tagged release of the Phase 1A surface: dual-language IR, portable `.tir`, storage drivers, host example, Restate hooks, and CI Phase A gates (R01–R08).

### Added

- CI Phase A quality gates (issue #81): unit coverage floor (Python 80%), Go
  trajir coverage floor (50%), Package smoke (wheel build + import), dedicated
  Security (pip-audit) job; branch protection docs list required checks and
  "up to date with main".
- Agent host loop example (`examples/host_loop`) using only the public client
  SDK with a stub model and optional sandbox mode (issue #65).
- Restate durable backend adapter package (`drivers.durable_backend.restate`)
  with process local step memo; injectable durable hooks on `make_run_step`
  (issue #66).
- Go filesystem CAS under `go/trajir/cas` (issue #74).
- File based projector policy loader (YAML subset/JSON) and `policy=` on
  `project_context` (issue #75).
- Maintainer PyPI publish steps expanded in `docs/RELEASE.md` (issue #76).
- `put_artifact` helper and optional `cas=` on thin `export_tir` / `import_tir`
  for fail closed rehydrate (issue #73).
- Local filesystem content addressed store (`trajectory_ir.storage.FileSystemCAS`)
  with sharded `cas/<2-hex>/<hash>` layout, hash verify on get, and
  `rehydrate_artifacts` for thin `.tir` packages (issue #62).
- S3 compatible CAS driver (`drivers.s3.S3CAS`) with the same sharded key layout
  and injectable client for tests; optional `boto3` extra (issue #63).
- PostgreSQL NodeLog driver (`drivers.postgres.PostgresNodeLog`) (issue #64).
- Phase 1A buildable core (nodes, NodeLog, effects, DBOS adapter, seal/resume gate, client SDK, kill_mid_deploy, R01/R02).
- Issue templates, PR template, DCO CI job, Ruff/Mypy in CI alongside unit/e2e/conformance.
- Maintainer note for branch protection on `main`.
- Go IR core hashing package under `go/` with shared `testdata/hash_vectors.json` parity tests against Python.
- Go SQLite NodeLog under `go/trajir/log` matching the Python append only IR log.
- Go effect classes and fail closed MCP mapping under `go/trajir/effects`.
- Go durable backend package (`trajir/durable`): local SQLite and memory step memoization; Temporal named as production target.
- Go block and gate under `go/trajir/resume` for non idempotent tool re-entry.
- Go RunStep seal path (project, durable infer, DECISION, tools, COMMIT_STEP).
- Go crash resume conformance tests (R01/R02 style) via cmd/crashagent.
- Go Temporal durable backend adapter under `go/trajir/durable/temporal` (optional cluster).
- Go client SDK under `go/trajir/client` (open, project, seal, exec, commit, resume, RunStep).
- Dependabot for Go, pip, and Actions; CI hash golden gates and govulncheck; CONTRIBUTING Go section.
- Go kill mid deploy demo under `go/examples/kill_mid_deploy` using trajir/client.
- Dependabot DCO exclusion in CI; Actions and modernc.org/sqlite dependency bumps.
- Python `.tir` thin/fat export and import with node hash verification (R05).
- Security hardening: `.tir` zip size/path limits, atomic TOOL_CALL claim (Python + Go),
  identity delimiter validation, tenant-scoped list/export, redacted export mode,
  Temporal TLS/API key config, safer import verification API.
- Go `.tir` thin/fat export and import (`trajir/tir`) with Python layout parity,
  hash verification, zip limits/path safety, and cross-language golden fixture.
- R05 conformance tests for `.tir` thin/fat round-trip and golden fixture load.
- R03 PURE recompute-on-resume: `requires_block_and_gate` / `RequiresBlockAndGate`,
  conformance + Go tests; only NON_IDEMPOTENT_WRITE is gated.
- R04 default context projector (`project_context` / `trajir/projector`) with
  CONSTRAINT+pinned budget safety and `BUDGET_IMPOSSIBLE` (RFC 8785 size metric).
- R06 sandbox mode (`RunMode.SANDBOX`) rejects `NON_IDEMPOTENT_WRITE`,
  `AGENT_SPAWN`, and `SENSITIVE` before side effects.
- R07 `graft_artifact_ref` / `trajir/graft` transfers artifact refs only (never THOUGHT).
- R08 projection redaction (`runtime/redact`, `trajir/redact`); shared with `.tir` redacted export.
- Maintainer release notes and process: `docs/RELEASE.md`, `docs/RELEASE_NOTES_0.1.0.md`.

### Changed

- Python `pip-audit` CI gate moved to the **Security (pip-audit)** job; unit helper
  remains for local `RUN_PIP_AUDIT=1`.
- CONTRIBUTING and infrastructure docs describe the CI gates that actually run.
- Lint cleanups for Ruff/Mypy on the core package and test harness.

### Fixed

## [v0.1.0-draft] - 2026-07-27

### Added

- `put_artifact` helper and optional `cas=` on thin `export_tir` / `import_tir` for fail closed rehydrate (issue #73).

- **Master Specification (`README.md`)**: The authoritative definition of Trajectory IR (Spec v0.2-draft).
- **Infrastructure Blueprint (`infrastructure.md`)**: Detailed DevOps rules targeting `local`, `server-s3`, and `k8s-fluid` profiles. Outlines the sharded CAS layout and fallback mechanisms.
- **Community Governance**: Added CNCF `CODE_OF_CONDUCT.md`.
- **Contribution Guidelines**: Added `CONTRIBUTING.md`, enforcing DCO sign-offs (`Signed-off-by`), Everything Claude Code (ECC) subagent suite integration, and governance accountability rules.
- **Security Policy**: Added `SECURITY.md`, detailing threat models specific to tool execution (Safety Boundary Bypasses, Seal Tampering, Cache Poisoning) and establishing GitHub Private Advisories for confidential reporting.
- **Quickstart Guide**: Added `QUICKSTART.md` for local prototyping (updated later to match real APIs).

### Changed

- **Session Storage Consolidation (formerly CLOOP)**: Folded CLOOP's session storage design (mutable short-term state, append-only event log, and sharded CAS artifact store) directly into Trajectory IR's unified database and storage schemas rather than maintaining a separate runtime project.
- **Declarative Memory Provisioning (formerly CAMI)**: Deferred Kubernetes declarative memory-provisioning claims and storage classes to an optional future phase without blocking core package portability or Phase 1A development.
- **Durable Execution Rebuild Strategy**: Delegated crash-safe step execution, lease/heartbeat coordination, and deterministic replay to hardened, pluggable third-party backends (**DBOS** and Restate) rather than rebuilding custom execution orchestration engines.
