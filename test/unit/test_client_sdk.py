import uuid
from pathlib import Path

import pytest

from trajectory_ir.client.python.trajectory_client import (
    commit_step,
    exec_tool,
    open_trajectory,
    project,
    resume,
    seal_decision,
)
from trajectory_ir.effects import EffectClass, OpenWorldOverrideRequired
from trajectory_ir.runtime.log import NodeLog
from trajectory_ir.runtime.tool import Tool


@pytest.fixture
def db_path(tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    return str(tmp_path / "test_client.sqlite")


def test_project_appends_project_context_node(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="test-t1", db_path=db_path)
    project(traj, step_n=1, context={"foo": "bar"})
    assert NodeLog(db_path).has("test-t1", "demo", 1, "PROJECT_CONTEXT")


def test_seal_decision_appends_decision_node(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="test-t2", db_path=db_path)
    seal_decision(traj, step_n=1, plan={"tool_calls": []})
    assert NodeLog(db_path).has("test-t2", "demo", 1, "DECISION")


def test_exec_tool_runs_idempotent_write_directly(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="test-t3", db_path=db_path)
    tool = Tool(name="noop", fn=lambda x: x + 1, effect_class=EffectClass.IDEMPOTENT_WRITE)
    result = exec_tool(traj, step_n=1, call={"args": {"x": 1}}, tool=tool, seq=2)
    assert result.result == 2


def test_commit_step_appends_commit_step_node(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="test-t4", db_path=db_path)
    commit_step(traj, step_n=1, seq=2)
    assert NodeLog(db_path).has("test-t4", "demo", 1, "COMMIT_STEP")


def test_exec_tool_two_non_idempotent_writes_same_step_distinct_seq(db_path):
    """Regression test: two NON_IDEMPOTENT_WRITE calls in same step should both succeed
    if they use distinct seq values, not falsely block the second as a duplicate."""
    traj = open_trajectory(tenant_id="demo", trajectory_id="test-t5", db_path=db_path)

    # First tool call with seq=2
    tool1 = Tool(name="add", fn=lambda x: x + 1, effect_class=EffectClass.NON_IDEMPOTENT_WRITE)
    result1 = exec_tool(traj, step_n=1, call={"args": {"x": 1}}, tool=tool1, seq=2)
    assert result1.result == 2

    # Second tool call with seq=4 (following the 2 + 2*i pattern)
    tool2 = Tool(name="mul", fn=lambda x: x * 2, effect_class=EffectClass.NON_IDEMPOTENT_WRITE)
    result2 = exec_tool(traj, step_n=1, call={"args": {"x": 3}}, tool=tool2, seq=4)
    assert result2.result == 6

    # Both should be logged without either being falsely blocked
    assert NodeLog(db_path).has("test-t5", "demo", 1, "TOOL_CALL", seq=2)
    assert NodeLog(db_path).has("test-t5", "demo", 1, "TOOL_CALL", seq=4)


def test_trajectory_reuses_single_nodelog_connection(db_path, monkeypatch):
    traj = open_trajectory(tenant_id="demo", trajectory_id="test-reuse", db_path=db_path)
    initial_log = traj._log

    project(traj, step_n=1, context={"initial": True})
    seal_decision(traj, step_n=1, plan={"plan": "reuse"})
    tool = Tool(name="echo", fn=lambda x: x, effect_class=EffectClass.READ_ONLY)
    exec_tool(traj, step_n=1, call={"args": {"x": 10}}, tool=tool, seq=2)
    commit_step(traj, step_n=1, seq=4)

    assert traj._log is initial_log


def test_trajectory_context_manager_and_close(db_path):
    import sqlite3

    with open_trajectory(tenant_id="demo", trajectory_id="test-cm", db_path=db_path) as traj:
        project(traj, step_n=1, context={"data": 123})
        conn = traj._log._conn

    # Once context manager exits, the connection should be closed
    with pytest.raises(sqlite3.ProgrammingError):
        conn.execute("SELECT 1")


def test_open_trajectory_with_uuid(db_path):
    traj_id = str(uuid.uuid4())
    traj = open_trajectory(tenant_id="demo", trajectory_id=traj_id, db_path=db_path)
    project(traj, step_n=1, context={"status": "ok"})
    seal_decision(traj, step_n=1, plan={"tool_calls": []})
    commit_step(traj, step_n=1, seq=2)
    traj.close()

    resumed = resume(trajectory_id=traj_id, tenant_id="demo", db_path=db_path)
    assert resumed.trajectory_id == traj_id
    resumed.close()


def test_open_trajectory_path_traversal_and_url_parameters(db_path, tmp_path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    traj_id = "../../tmp/evil?mode=ro&immutable=1"
    traj = open_trajectory(tenant_id="demo", trajectory_id=traj_id, db_path=db_path)
    project(traj, step_n=1, context={"safe": True})
    traj.close()

    assert not (tmp_path / "evil.sqlite").exists()
    assert not (tmp_path / f"{traj_id}.sqlite").exists()
    assert NodeLog(db_path).has(traj_id, "demo", 1, "PROJECT_CONTEXT")


def test_exec_tool_refuses_open_world_tagged_read_only(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="ow-1", db_path=db_path)
    tool = Tool(
        name="bash",
        fn=lambda cmd: cmd,
        effect_class=EffectClass.READ_ONLY,
    )
    with pytest.raises(OpenWorldOverrideRequired, match="OPEN_WORLD_OVERRIDE_REQUIRED"):
        exec_tool(traj, step_n=1, call={"args": {"cmd": "cat f"}}, tool=tool, seq=2)


def test_exec_tool_allows_open_world_with_explicit_override(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="ow-2", db_path=db_path)
    tool = Tool(
        name="bash",
        fn=lambda cmd: cmd,
        effect_class=EffectClass.READ_ONLY,
        allow_open_world_override=True,
    )
    result = exec_tool(traj, step_n=1, call={"args": {"cmd": "cat f"}}, tool=tool, seq=2)
    assert result.result == "cat f"


def test_exec_tool_allows_open_world_when_honestly_non_idempotent(db_path):
    traj = open_trajectory(tenant_id="demo", trajectory_id="ow-3", db_path=db_path)
    tool = Tool(
        name="bash",
        fn=lambda cmd: cmd,
        effect_class=EffectClass.NON_IDEMPOTENT_WRITE,
    )
    result = exec_tool(traj, step_n=1, call={"args": {"cmd": "echo hi"}}, tool=tool, seq=2)
    assert result.result == "echo hi"


def test_open_trajectory_does_not_pollute_cwd_with_trajectory_id_sqlite(
    db_path, tmp_path, monkeypatch
):
    monkeypatch.chdir(tmp_path)
    traj_id = "test-no-cwd-pollution"
    traj = open_trajectory(tenant_id="demo", trajectory_id=traj_id, db_path=db_path)
    project(traj, step_n=1, context={"clean": True})
    traj.close()

    assert not (tmp_path / f"{traj_id}.sqlite").exists()
    assert Path(db_path).exists()


def test_resume_forwards_events_to_console_sink(db_path):
    class _Capture:
        def __init__(self):
            self.events = []

        def emit(self, event):
            self.events.append(event)

    with open_trajectory(
        tenant_id="demo", trajectory_id="test-resume-sink", db_path=db_path, durable=False
    ) as traj:
        project(traj, step_n=1, context={"step": 1})

    sink = _Capture()
    with resume(
        trajectory_id="test-resume-sink",
        tenant_id="demo",
        db_path=db_path,
        console_sink=sink,
        durable=False,
    ) as resumed:
        seal_decision(resumed, step_n=2, plan={"tool_calls": []})
        commit_step(resumed, step_n=2, seq=2)

    kinds = [event["kind"] for event in sink.events]
    assert "node.appended" in kinds
    assert "seal.created" in kinds


@pytest.mark.parametrize("call", [{"name": "ping"}, {"name": "ping", "args": None}])
@pytest.mark.parametrize("effect_class", [EffectClass.PURE, EffectClass.NON_IDEMPOTENT_WRITE])
def test_exec_tool_missing_or_none_args_runs_zero_arg_tool(db_path, call, effect_class):
    case = "none" if "args" in call else "missing"
    with open_trajectory(
        tenant_id="demo",
        trajectory_id=f"test-no-args-{effect_class.value}-{case}",
        db_path=db_path,
        durable=False,
    ) as traj:
        tool = Tool(name="ping", fn=lambda: "ok", effect_class=effect_class)
        result = exec_tool(traj, step_n=1, call=call, tool=tool, seq=2)
    assert result.result == "ok"


@pytest.mark.parametrize("bad_args", [["a"], [], "not-a-mapping", 42])
def test_exec_tool_non_mapping_args_raises_type_error(db_path, bad_args):
    with open_trajectory(
        tenant_id="demo", trajectory_id="test-bad-args", db_path=db_path, durable=False
    ) as traj:
        tool = Tool(name="ping", fn=lambda: "ok", effect_class=EffectClass.PURE)
        with pytest.raises(TypeError, match="ping"):
            exec_tool(traj, step_n=1, call={"name": "ping", "args": bad_args}, tool=tool, seq=2)
