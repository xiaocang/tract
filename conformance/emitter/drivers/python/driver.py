"""Python scenarios invoked by the black-box emitter conformance runner."""
import asyncio
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import sys
from threading import Barrier, Event

SOURCE = Path(__file__).resolve()
REPO_ROOT = SOURCE.parents[4]
sys.path.insert(0, str(REPO_ROOT / "examples" / "emitters" / "python"))

import tract


def disabled(variant):
    original_entries = set(Path.cwd().iterdir())
    if variant == "empty-env":
        assert os.environ.get("TRACT_EVIDENCE") == ""
    else:
        assert "TRACT_EVIDENCE" not in os.environ

    sentinel = RuntimeError("original business exception")
    try:
        with tract.scope("tck01.scope") as emit:
            emit("tck01.done", {"ok": True} if variant == "business-error" else {"poison": object()})
            print("TCK01-CALLBACK-OK")
            if variant == "business-error":
                raise sentinel
    except RuntimeError as exc:
        if exc is not sentinel:
            raise
    else:
        assert variant != "business-error", "the emitter swallowed the business exception"
    assert set(Path.cwd().iterdir()) == original_entries


def session(variant):
    with tract.scope("tck02.scope") as emit:
        emit("tck02.marker", {"which": {"first": "A", "second": "B"}[variant]})


def start(emit):
    emit("tck03.start", {"step": 1})


async def locations():
    def nested(emit):
        emit("tck03.nested", {"step": 2})

    async def async_done(emit):
        await asyncio.sleep(0)
        emit("tck03.async_done", {"step": 3})

    with tract.scope("tck03.scope") as emit:
        start(emit)
        nested(emit)
        await async_done(emit)
        emit("tck03.done", {"ok": True})


def source_locations(variant):
    asyncio.run(locations())
    if variant == "root-outside":
        return
    with Path(os.environ["TRACT_EVIDENCE"]).open(encoding="utf-8") as evidence:
        records = [json.loads(line) for line in evidence]
    sources = {record["name"]: record["src"] for record in records if record.get("kind") == "emit"}
    expected = {
        "tck03.start": "start",
        "tck03.nested": "nested",
        "tck03.async_done": "async_done",
        "tck03.done": "locations",
    }
    assert sources.keys() == expected.keys()
    for event, function in expected.items():
        source = sources[event]
        assert source["file"] == SOURCE.relative_to(REPO_ROOT).as_posix(), source
        assert source["func"] == function and source["line"] > 0, source


class SentinelError(Exception):
    pass


def exception():
    sentinel = SentinelError("TCK04-SENTINEL-TCK04-SENTINEL-7f3a9c")
    try:
        with tract.scope("tck04.scope") as emit:
            emit("tck04.before", {"phase": "before"})
            raise sentinel
    except BaseException as exc:
        if exc is sentinel:
            raise
    print("TCK04-SENTINEL-REPLACED", file=sys.stderr)
    raise SystemExit(3)


def values(variant):
    data = {
        "null_field": None, "zero": 0, "false_field": False, "empty": "",
        "num": 42, "num_str": "42", "nested": {"a": 1, "b": [True, None, "x"]},
        "extra": "kept",
    }
    with tract.scope("tck05.scope") as emit:
        if variant == "unsupported":
            emit("tck05.values", {"num": 42, "bad": float("nan")})
            emit("tck05.after", {"continued": True})
            return
        if variant == "missing":
            del data["null_field"]
        elif variant == "coerced":
            data["num"] = "42"
        emit("tck05.values", data)


def concurrent():
    workers = 4
    barrier = Barrier(workers, timeout=5)
    closed = [Event() for _ in range(workers)]

    def observe(index):
        data = {"tag": index + 1}
        with tract.scope("tck06.scope") as emit:
            emit("tck06.tag", data)
            barrier.wait()
            emit("tck06.mid", data)
            barrier.wait()
            if index:
                assert closed[index - 1].wait(timeout=5)
            emit("tck06.done", data)
        closed[index].set()

    with ThreadPoolExecutor(max_workers=workers) as pool:
        list(pool.map(observe, range(workers)))


def lineage(variant):
    started = Event()
    release = Event()

    def complete(work):
        work.emit("tck07.work.done", {"n": 1})
        work.finish()

    def delayed(work):
        started.set()
        assert release.wait(timeout=5)
        complete(work)

    with ThreadPoolExecutor(max_workers=1) as pool:
        try:
            with tract.async_scope("tck07.scope") as (_, spawn):
                pool.submit(complete, spawn("tck07.spawn")).result(timeout=5)
                if variant == "pending":
                    pending = pool.submit(delayed, spawn("tck07.spawn"))
                    assert started.wait(timeout=5)
        finally:
            release.set()
        if variant == "pending":
            pending.result(timeout=5)


def frames(variant):
    samples = {
        "bounded": (1, -2, 0, 2), "over-positive": (3, 1),
        "over-negative": (-3, 1), "zero-sample": (),
    }
    with tract.scope("tck08.scope") as emit:
        for delta in samples[variant]:
            emit("tck08.frame", {"delta": delta})


def main(case, variant):
    if case == "01":
        disabled(variant)
    elif case == "02":
        session(variant)
    elif case == "03":
        source_locations(variant)
    elif case == "04":
        exception()
    elif case == "05":
        values(variant)
    elif case == "06":
        concurrent()
    elif case == "07":
        lineage(variant)
    elif case == "08":
        frames(variant)
    else:
        raise SystemExit(f"Unknown emitter case: {case}")


if __name__ == "__main__":
    main(*sys.argv[1:])
