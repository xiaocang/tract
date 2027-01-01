"""Regression tests for the Python emitter's evidence boundary."""
from collections import OrderedDict
import json
import os
from pathlib import Path
import subprocess
import sys

import pytest

from test_async import by_name, read_evidence, scope_close, scope_root
import tract


def test_scope_preserves_exception_identity_and_records_only_its_type():
    class Sentinel(Exception):
        def __str__(self):
            raise AssertionError("emitter must not read the message")

    sentinel = Sentinel("private payload")
    with pytest.raises(Sentinel) as raised:
        with tract.scope("emitter.exception.identity") as emit:
            emit("emitter.before_exception")
            raise sentinel

    assert raised.value is sentinel
    records = read_evidence()
    root = scope_root(records, "emitter.exception.identity")
    close = scope_close(records, root["id"])
    assert close["complete"] is False
    assert close["pending_async"] == 0
    assert close["err"] == {"type": "Sentinel"}


def test_unwritable_close_preserves_exception_identity(monkeypatch):
    write = tract._write

    def fail_close(record):
        if record["type"] == "close":
            raise OSError("simulated I/O fault")
        write(record)

    monkeypatch.setattr(tract, "_write", fail_close)
    sentinel = RuntimeError("original")
    with pytest.raises(RuntimeError) as raised:
        with tract.scope("emitter.exception.write_failure"):
            raise sentinel
    assert raised.value is sentinel

    with tract.scope("emitter.close.write_failure"):
        pass
    records = read_evidence()
    for name in ("emitter.exception.write_failure", "emitter.close.write_failure"):
        root = scope_root(records, name)
        assert not any(r["type"] == "close" and r["scope_id"] == root["id"] for r in records)


def test_values_keep_type_and_presence():
    data = {
        "null": None, "zero": 0, "false": False, "empty": "",
        "number": 42, "string": "42", "nested": [{"x": None}, 1.5],
    }
    with tract.scope("emitter.values") as emit:
        emit("emitter.values.raw", data)

    records = read_evidence()
    root = scope_root(records, "emitter.values")
    actual = by_name(records, root["id"], "emitter.values.raw")["data"]
    assert actual == data
    assert all(type(actual[k]) is type(v) for k, v in data.items())
    assert "missing" not in actual
    assert scope_close(records, root["id"])["complete"] is True


def test_dict_subclasses_preserve_top_level_and_nested_fields():
    ordered = OrderedDict([("false", False), ("zero", 0)])
    with tract.scope("emitter.dict_subclasses") as emit:
        emit("emitter.ordered.top", ordered)
        emit("emitter.ordered.nested", {"value": ordered})

    records = read_evidence()
    root = scope_root(records, "emitter.dict_subclasses")
    expected = {"false": False, "zero": 0}
    top = by_name(records, root["id"], "emitter.ordered.top")["data"]
    nested = by_name(records, root["id"], "emitter.ordered.nested")["data"]["value"]
    for actual in (top, nested):
        assert actual == expected
        assert type(actual["false"]) is bool
        assert type(actual["zero"]) is int
    assert scope_close(records, root["id"])["complete"] is True


def test_dict_subclass_items_override_cannot_change_payload():
    class StringifyingDict(dict):
        def items(self):
            return [("answer", "42")]

    data = StringifyingDict(answer=42)
    with tract.scope("emitter.dict_subclass_items") as emit:
        emit("emitter.dict_subclass_value", {"value": data})

    records = read_evidence()
    root = scope_root(records, "emitter.dict_subclass_items")
    actual = by_name(records, root["id"], "emitter.dict_subclass_value")["data"]
    assert actual == {"value": {"answer": 42}}
    assert scope_close(records, root["id"])["complete"] is True


@pytest.mark.parametrize(
    "bad",
    [
        float("nan"), float("inf"), {1: "a", "1": "b"},
        OrderedDict([(1, "a"), ("1", "b")]), (42,), object(),
    ],
)
def test_invalid_fact_is_dropped_and_following_fact_is_recorded(bad):
    with tract.scope("emitter.payload.rejected") as emit:
        emit("emitter.invalid", {"value": bad})
        emit("emitter.after_invalid", {"continued": True})

    records = read_evidence()
    roots = [r for r in records if r.get("name") == "emitter.payload.rejected"]
    root = roots[-1]
    scoped_records = [r for r in records if r.get("scope_id") == root["id"]]
    assert not any(r.get("name") == "emitter.invalid" for r in scoped_records)
    assert by_name(scoped_records, root["id"], "emitter.after_invalid")["data"]["continued"] is True
    close = scope_close(scoped_records, root["id"])
    assert close["complete"] is False
    assert close["err"] == {"type": "ValueError"}


def test_cycle_is_dropped_and_following_fact_is_recorded():
    cycle = []
    cycle.append(cycle)
    with tract.scope("emitter.payload.cycle") as emit:
        emit("emitter.invalid", {"cycle": cycle})
        emit("emitter.after_invalid", {"continued": True})

    records = read_evidence()
    root = scope_root(records, "emitter.payload.cycle")
    assert not any(r.get("name") == "emitter.invalid" and r.get("scope_id") == root["id"] for r in records)
    assert by_name(records, root["id"], "emitter.after_invalid")["data"]["continued"] is True
    assert scope_close(records, root["id"])["complete"] is False


def test_unavailable_emit_source_drops_event_and_closes_incomplete():
    with tract.scope("emitter.source.unavailable") as emit:
        exec(compile("emit('emitter.invalid')", "<unavailable>", "exec"), {"emit": emit})

    records = read_evidence()
    root = scope_root(records, "emitter.source.unavailable")
    assert not any(r.get("name") == "emitter.invalid" and r.get("scope_id") == root["id"] for r in records)
    close = scope_close(records, root["id"])
    assert close["complete"] is False
    assert close["err"] == {"type": "_SourceError"}


@pytest.mark.parametrize(
    "root_mode",
    [
        "git", "explicit", "outside", "missing", "disabled", "unwritable",
        "git-relative", "explicit-relative", "outside-relative",
    ],
)
def test_session_from_subdirectory(tmp_path, root_mode):
    relative_source = root_mode.endswith("-relative")
    root_mode = root_mode.removesuffix("-relative")
    checkout = tmp_path / "checkout"
    source = checkout / "src" / "nested"
    source.mkdir(parents=True)
    if root_mode != "missing":
        (checkout / ".git").write_text("gitdir: example\n", encoding="utf-8")
    cwd = checkout / "elsewhere"
    cwd.mkdir()
    evidence = tmp_path / "stdout.jsonl"
    env = os.environ.copy()
    env.pop("TRACT_SOURCE_ROOT", None)
    env["PYTHONPATH"] = str(Path(tract.__file__).parent)
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    env["TRACT_EVIDENCE"] = str(evidence)
    if root_mode == "explicit":
        env["TRACT_SOURCE_ROOT"] = str(checkout / "src")
    elif root_mode == "outside":
        env["TRACT_SOURCE_ROOT"] = str(cwd)
    elif root_mode == "disabled":
        env.pop("TRACT_EVIDENCE")
    elif root_mode == "unwritable":
        env["TRACT_EVIDENCE"] = str(tmp_path / "missing-dir" / evidence.name)

    script = source / "probe.py"
    script.write_text(
        "import asyncio, sys, tract\n"
        "def observe(emit):\n"
        "    emit('probe.fact', {'tag': sys.argv[1], 'text': '\\u4e2d'})\n"
        "async def main():\n"
        "    with tract.scope('probe.scope') as emit:\n"
        "        await asyncio.sleep(0)\n"
        "        observe(emit)\n"
        "    print('callback-ok')\n"
        "asyncio.run(main())\n",
        encoding="utf-8",
    )
    if relative_source:
        command = [
            sys.executable, "-c",
            "import runpy, sys; runpy.run_path(sys.argv.pop(1), run_name='__main__')",
            os.path.relpath(script, cwd),
        ]
    else:
        command = [sys.executable, str(script)]
    for tag in ("first", "second"):
        result = subprocess.run(
            [*command, tag], cwd=cwd, env=env,
            capture_output=True, text=True, check=True, timeout=10,
        )
        assert result.stdout.strip() == "callback-ok"

    if root_mode in {"disabled", "unwritable"}:
        assert not evidence.exists()
        assert not list(cwd.iterdir())
        return

    raw = evidence.read_bytes()
    assert raw.startswith(b"{") and raw.endswith(b"\n")
    assert b"\r" not in raw
    records = [json.loads(line) for line in raw.decode("utf-8").splitlines()]
    assert records[0]["type"] == "meta"
    if root_mode in {"outside", "missing"}:
        assert len(records) == 1
        return

    assert [r["type"] for r in records] == ["meta", "event", "event", "close"]
    file = "nested/probe.py" if root_mode == "explicit" else "src/nested/probe.py"
    assert records[1]["src"] == {"file": file, "func": "main", "line": 5}
    assert records[2]["src"] == {"file": file, "func": "observe", "line": 3}
    assert records[2]["data"] == {"tag": "second", "text": "\u4e2d"}
    assert records[3]["complete"] is True
