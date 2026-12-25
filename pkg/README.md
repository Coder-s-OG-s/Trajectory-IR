<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/Coder-s-OG-s/Trajectory-IR/main/docs/assets/readme/logo-dark.png">
  <img src="https://raw.githubusercontent.com/Coder-s-OG-s/Trajectory-IR/main/docs/assets/readme/logo-light.png" alt="Trajectory IR logo" width="150">
</picture>

<h1>Trajectory IR for Python</h1>

**A flight recorder for AI agent runs.**

Record what an agent decided and did as typed, hash-linked nodes,<br>
then export the run as a `.tir` package anyone can verify.

[![CI](https://github.com/Coder-s-OG-s/Trajectory-IR/actions/workflows/ci.yml/badge.svg)](https://github.com/Coder-s-OG-s/Trajectory-IR/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.securityscorecards.dev/projects/github.com/Coder-s-OG-s/Trajectory-IR/badge)](https://scorecard.dev/viewer/?uri=github.com/Coder-s-OG-s/Trajectory-IR)
[![License](https://img.shields.io/badge/License-Apache_2.0-blue.svg)](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/LICENSE)

</div>

## Install

```bash
pip install trajectory-ir
```

Python 3.11 or newer. The base install covers the client, the node log, projection, and `.tir` export. Extras add a backend:

| Extra | Adds |
|---|---|
| `trajectory-ir[dbos]` | Durable steps on DBOS |
| `trajectory-ir[postgres]` | The node log on Postgres |
| `trajectory-ir[s3]` | Artifact storage on S3 compatible stores |

## Record a run and verify it

```python
from trajectory_ir.client.python.trajectory_client import (
    commit_step,
    exec_tool,
    open_trajectory,
    project,
    seal_decision,
)
from trajectory_ir.effects import EffectClass
from trajectory_ir.package import export_tir, load_tir
from trajectory_ir.runtime.log import NodeLog
from trajectory_ir.runtime.tool import Tool

echo = Tool(name="echo", fn=lambda msg: msg, effect_class=EffectClass.PURE)

with open_trajectory(tenant_id="demo", trajectory_id="run-1", db_path="run.sqlite") as run:
    project(run, step_n=1, context={"goal": "hello"})
    # The plan is sealed before any tool runs.
    plan = {"tool_calls": [{"name": "echo", "args": {"msg": "hi"}}]}
    seal_decision(run, step_n=1, plan=plan)
    result = exec_tool(run, step_n=1, call={"args": {"msg": "hi"}}, tool=echo, seq=2)
    commit_step(run, step_n=1, seq=4)
print(result.result)  # hi

log = NodeLog("run.sqlite")
export_tir(log, "run-1", "run.tir", tenant_id="demo")
log.close()

package = load_tir("run.tir")  # checks every node hash
print([node["kind"] for node in package.nodes])
```

`load_tir` raises `TirVerificationError` if a recorded step no longer matches its hash. Someone who rewrites the package can recompute the hashes, so to catch deliberate edits or missing steps, sign it with `sign_package` and load it with `trusted_keys=[...]`.

## What it does

- **Seals the plan.** The model's decision is frozen before any tool with side effects runs.
- **Classifies every tool call** by its effect, and assumes the worst when it does not know.
- **Does not blindly retry a dangerous call** after a crash. It stops and waits for a person.
- **Exports the run** as a `.tir` package that is checked by content hash, on any runtime.

It sits on top of durable execution engines such as Temporal, DBOS, and Restate. It does not replace them, and it is not another agent framework.

## Go and Python

Go is the primary SDK, and this package is the Python reference port. A `.tir` file written here also loads and verifies in Go.

The `trajir` command line tool, the coding agent plugins, and the LangGraph and Google ADK guards live in the [repository](https://github.com/Coder-s-OG-s/Trajectory-IR). They are not part of this package.

## More

- [Python quickstart](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/QUICKSTART.md)
- [Audit walkthrough](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/docs/AUDIT_WALKTHROUGH.md): record a run, verify it, and see an edited copy fail
- [Scope and non-goals](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/docs/SCOPE_AND_NON_GOALS.md)
- [Specification](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/docs/MASTER_SPECIFICATION.md)
- [Changelog](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/CHANGELOG.md)
- [Security policy](https://github.com/Coder-s-OG-s/Trajectory-IR/blob/main/SECURITY.md)
