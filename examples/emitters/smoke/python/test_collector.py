import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "python"))
import tract
import pytest


def test_records_evidence():
    with tract.scope("emitter.smoke") as emit:
        emit("emitter.done", {"ok": True})
        emit("emitter.empty", {})


def test_exception_closes_scope():
    with pytest.raises(RuntimeError, match="expected exception"):
        with tract.scope("emitter.exception") as emit:
            emit("emitter.before_exception")
            raise RuntimeError("expected exception")


def test_bad_payload_does_not_interrupt_business():
    with tract.scope("emitter.swallowed") as emit:
        emit("emitter.bad", {"value": float("nan")})


def test_key_collision_does_not_interrupt_business():
    with tract.scope("emitter.swallowed") as emit:
        emit("emitter.bad", {"values": {1: "a", "1": "b"}})


def test_callbacks_accept_keyword_arguments():
    with tract.async_scope("emitter.keywords") as (emit, spawn):
        emit(event="emitter.keyword", data={"ok": True})
        work = spawn(spawn_name="emitter.launch")
        work.emit(event="emitter.child", data={"ok": True})
        work.finish()
