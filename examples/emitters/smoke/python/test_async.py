"""Spawn, parent_id and outstanding-work accounting for the Python collector."""
import json
import os
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "python"))
from tract import async_scope


def read_evidence():
    path = os.environ["TRACT_EVIDENCE"]
    with open(path, encoding="utf-8") as f:
        return [json.loads(line) for line in f if line.strip()]


def scope_root(records, name):
    return next(r for r in records if r["type"] == "event" and r["kind"] == "scope" and r["name"] == name)


def scope_close(records, root_id):
    return next(r for r in records if r["type"] == "close" and r["scope_id"] == root_id)


def by_name(records, scope_id, name):
    return next(r for r in records if r["type"] == "event" and r["scope_id"] == scope_id and r["name"] == name)

def test_spawn_write_failure_closes_incomplete():
    with async_scope("async.spawn.failure") as (_emit, spawn):
        work = spawn("work\udcff")
        assert work.id == ""
        work.emit("async.work.done")
        work.finish()
    records = read_evidence()
    close = scope_close(records, scope_root(records, "async.spawn.failure")["id"])
    assert close["complete"] is False
    assert close["pending_async"] == 0
    assert close["err"] == {"type": "UnicodeEncodeError"}


def test_spawn_links_parent_and_closes_reliably():
    with async_scope("async.finished") as (emit, spawn):
        emit("async.request", {"ok": True})
        work = spawn("async.work")
        assert work.id
        work.emit("async.work.done", {"ok": True})
        work.finish()

    records = read_evidence()
    root = scope_root(records, "async.finished")
    launch = by_name(records, root["id"], "async.work")
    assert launch["kind"] == "spawn"
    target = by_name(records, root["id"], "async.work.done")
    assert target["parent_id"] == launch["id"]
    close = scope_close(records, root["id"])
    assert close["complete"] is True
    assert close["pending_async"] == 0


def test_unfinished_spawn_is_not_a_complete_close():
    with async_scope("async.orphan") as (_emit, spawn):
        work = spawn("async.work")
        work.emit("async.work.done", {"ok": True})
        # no finish(): the work is still outstanding when the scope ends

    records = read_evidence()
    root = scope_root(records, "async.orphan")
    close = scope_close(records, root["id"])
    assert close["complete"] is False
    assert close["pending_async"] == 1


def test_finish_is_idempotent_and_silent_after_close():
    with async_scope("async.late-finish") as (_emit, spawn):
        work = spawn("async.work")
    before = len(read_evidence())

    work.finish()
    work.finish()

    assert len(read_evidence()) == before


def test_spawn_ids_stay_unique_when_threads_start_together():
    import threading

    import tract

    barrier = threading.Barrier(12)
    launched = []
    guard = threading.Lock()

    with tract.async_scope("async.threads") as (_emit, spawn):
        def worker():
            barrier.wait(timeout=5)
            work = spawn("async.work")
            with guard:
                launched.append(work.id)
            work.emit("async.work.done", {})
            work.finish()

        threads = [threading.Thread(target=worker) for _ in range(12)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()

    assert len(set(launched)) == 12
    records = read_evidence()
    root = scope_root(records, "async.threads")
    close = scope_close(records, root["id"])
    assert close["complete"] is True
    assert close["pending_async"] == 0


def test_an_event_holding_the_lock_finishes_before_the_close(monkeypatch):
    import threading

    import tract

    entered = threading.Event()
    release = threading.Event()
    real_write = tract._write

    def blocking_write(record):
        if record.get("name") == "async.slow":
            entered.set()
            assert release.wait(timeout=5)
        real_write(record)

    monkeypatch.setattr(tract, "_write", blocking_write)

    with tract.async_scope("async.race-writer-wins") as (_emit, spawn):
        work = spawn("async.work")

        def late():
            work.emit("async.slow", {"ok": True})
            work.finish()

        writer = threading.Thread(target=late)
        writer.start()
        assert entered.wait(timeout=5), "the writer never reached the record it was meant to stall"
        release.set()
        writer.join()

    records = read_evidence()
    root = scope_root(records, "async.race-writer-wins")
    names = [r.get("name") for r in records if r.get("scope_id") == root["id"]]
    assert "async.slow" in names
    assert names.index("async.slow") < len(names) - 1  # the close is last in this scope
    close = scope_close(records, root["id"])
    assert close["pending_async"] == 0


def test_an_event_after_the_close_is_dropped():
    import threading

    import tract

    with tract.async_scope("async.race-close-wins") as (_emit, spawn):
        work = spawn("async.work")
        work.finish()

    writer = threading.Thread(target=lambda: work.emit("async.slow", {"ok": True}))
    writer.start()
    writer.join()

    records = read_evidence()
    root = scope_root(records, "async.race-close-wins")
    names = [r.get("name") for r in records if r.get("scope_id") == root["id"]]
    assert "async.slow" not in names


def test_finish_from_another_thread_after_the_close_keeps_the_count_non_negative():
    import threading

    import tract

    with tract.async_scope("async.race-finish") as (_emit, spawn):
        work = spawn("async.work")

    threads = [threading.Thread(target=work.finish) for _ in range(8)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()

    records = read_evidence()
    root = scope_root(records, "async.race-finish")
    close = scope_close(records, root["id"])
    assert close["pending_async"] == 1
    assert close["complete"] is False
