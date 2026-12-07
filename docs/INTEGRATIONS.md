# Integrations

Trajectory IR connects to hosts three ways:

1. **Evidence sidecar** — in-process wrap of `execute_tool` (LangGraph reference)
   so a `DECISION` is sealed **before** the world changes, then `trajir verify`
   on the `.tir` pack. Canonical guide: [EVIDENCE_SIDECAR.md](EVIDENCE_SIDECAR.md).
2. **MCP server** — stdio tools for status / export / import / signature verify
   (below). Project-local MCP config is written by the one-step installer.
   Those entries do not seal the host's own tools and do not reimplement IR.
3. **Agent hooks.** `trajir hook` seals each tool call of Claude Code, Grok CLI,
   Codex, Gemini CLI, Cursor and Copilot CLI before it runs and records its result.
   The Claude Code and Grok CLI plugins and `trajir install <agent>` wire it up. Guide:
   [AGENT_PLUGINS.md](AGENT_PLUGINS.md).

---

## Evidence sidecar (TURNING_POINT)

| Piece | Path |
|-------|------|
| Wrap | [`integrations/langgraph`](../integrations/langgraph/) (`TrajIRToolGuard`) |
| Verify CLI | `go build -o trajir.exe ./cmd/trajir` → `trajir verify pack.tir` |
| Console | `trajir-console` on **127.0.0.1:8787** only; Evidence tab |
| OTel | [`integrations/otel`](../integrations/otel/) — **correlate after seal**, not CoE alone |
| Install | `scripts/install_evidence_sidecar.ps1` |

Do not claim Chain-of-Evidence from a post-hoc OTLP collector.

---

## MCP (primary host protocol)

Trajectory IR exposes agent hosts through a **Model Context Protocol (MCP)**
server. `scripts/install_claude.ps1` and `scripts/install_claude.sh` write
project-local config for Claude Code, Cursor, VS Code, Gemini CLI, and Codex.
Those entries start `trajir-mcp`. They do not seal the host's own tools.
Sealing the host's tools is the hook path in [AGENT_PLUGINS.md](AGENT_PLUGINS.md).
`trajir mcp` runs the same server from the single `trajir` binary.

## Architecture

```text
AI host (Claude Code, Cursor, …)
        │  MCP stdio
        ▼
  trajir-mcp  (this repository, Go)
        │
        ▼
  trajir/client + trajir/tir + NodeLog
```

| Layer | Repository | Role |
|-------|------------|------|
| IR core + MCP server | **Trajectory-IR** (this repo) | Semantics, tools, releases |
| Host plugins / configs | **Trajectory-IR** (`plugins/`, `trajir install`) | Hooks, install config, skills. Kept here so hook payloads and the IR are tested together |

## Binary

```bash
cd go
go build -o trajir-mcp ./cmd/trajir-mcp
# or: go run ./cmd/trajir-mcp
```

The server speaks MCP over **stdio** until the client disconnects.

## Tools (v0.1.0)

| Tool | Purpose |
|------|---------|
| `trajectory_status` | Node counts by kind, seal count, paths for a workdir trajectory |
| `trajectory_export_tir` | Export thin (default) or fat `.tir` package |
| `trajectory_import_tir` | Load + hash-verify a `.tir` (no NodeLog write) |
| `trajectory_verify_signature` | Optional `trajir-pkg-sig-v1` verify; unsigned OK unless `require_signature` |

### Common arguments

- `work_dir` — directory holding `nodes.sqlite` (and `memo.sqlite` when opening a client)
- `tenant_id` / `trajectory_id` — IR identity
- `path` / `dest` — filesystem paths for packages

## Example host config (Claude Code / Cursor style)

```json
{
  "mcpServers": {
    "trajectory-ir": {
      "command": "/absolute/path/to/trajir-mcp",
      "args": []
    }
  }
}
```

Use an absolute path to the built binary. Do not put private signing keys in
config files; use environment variables when signing tools are added.

### Workspace confinement

| Variable | Meaning |
|----------|---------|
| `TRAJIR_MCP_ROOT` | Approved workspace root. All `work_dir`, `dest`, and `path` values must resolve under this directory. When it is unset, the server uses an absolute `CLAUDE_PROJECT_DIR` if Claude Code set one, or the single workspace directory the client reports. Otherwise the tool call fails. The process working directory is not a root. |

This bounds prompt-injected tool paths (CWE-73). Host configs should set
`TRAJIR_MCP_ROOT` to the project directory. The server does not fall back
to the process working directory.

`nodes.sqlite` and `memo.sqlite` under a work dir must not be **symlinks**
(CWE-59). Symlinked leaves that point outside the workspace are rejected before open.

```json
{
  "mcpServers": {
    "trajectory-ir": {
      "command": "/absolute/path/to/trajir-mcp",
      "args": [],
      "env": {
        "TRAJIR_MCP_ROOT": "/absolute/path/to/project"
      }
    }
  }
}
```

## Non-goals

- Agent graph orchestration (LangGraph-class)
- Replacing Temporal / DBOS crash engines
- Multi-tenant SaaS control plane
- Fluid productization

## Security notes

- Treat untrusted `.tir` paths carefully; import verifies node hashes/seals.
- Signature verify fails closed on tamper; unsigned packages remain valid by default.
- Prefer fixing signature P0 issues (#186, #188) before relying on signed packages in production hosts.

## Related

- Package format: [`docs/MASTER_SPECIFICATION.md`](MASTER_SPECIFICATION.md) §9 / §9.1
- Go client: `go/trajir/client`
- Implementation: `go/trajir/mcp`, `go/cmd/trajir-mcp`
