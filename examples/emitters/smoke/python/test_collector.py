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


def test_swallowed_bad_payload_stays_incomplete():
    with tract.scope("emitter.swallowed") as emit:
        try:
            emit("emitter.bad", {"value": float("nan")})
        except ValueError:
            pass


def test_swallowed_key_collision_stays_incomplete():
    with tract.scope("emitter.swallowed") as emit:
        try:
            emit("emitter.bad", {"values": {1: "a", "1": "b"}})
        except ValueError:
            pass
