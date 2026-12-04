"""Minimal stdlib-only tract-evidence/0.1 collector; copy this file into your project."""
import contextlib
import inspect
import json
import os
import pathlib
import threading
import time
import uuid

_path = os.environ.get("TRACT_EVIDENCE", "")
_lock = threading.Lock()
_seq = 0
_run = uuid.uuid4().hex if _path else ""

def _write(record):
    if not _path:
        return
    text = json.dumps(record, separators=(",", ":"), ensure_ascii=False, allow_nan=False)
    if json.loads(text) != record:
        raise ValueError("record does not survive JSON encoding")  # e.g. keys that collide as strings
    # Reopen per record so a short-lived test process leaves complete lines.
    with _lock, open(_path, "a", encoding="utf-8") as f:
        f.write(text + "\n")

def _src():
    here = os.path.abspath(__file__)
    for frame in inspect.stack()[1:]:
        if os.path.abspath(frame.filename) != here and "contextlib.py" not in frame.filename:
            file = os.path.relpath(frame.filename, os.getcwd()).replace(os.sep, "/")
            return {"file": pathlib.PurePosixPath(file).as_posix(), "line": frame.lineno, "func": frame.function}
    return {}

def _id():
    global _seq
    _seq += 1
    return f"{_run}-{_seq}"

if _path:
    open(_path, "w", encoding="utf-8").close()  # one fresh session per process
    _write({"type":"meta", "spec":"tract-evidence/0.1", "run_id":_run, "sdk":"tract-python/0.1", "ts":time.time_ns()})

@contextlib.contextmanager
def scope(name):
    """Yield an emit(name, data) function and write close on every exit."""
    if not _path:
        yield lambda event, data=None: None
        return
    root = _id(); trace = _run; seq = 1
    _write({"type":"event", "id":root, "trace_id":trace, "scope_id":root, "seq":seq, "name":name, "kind":"scope", "src":_src()})
    broken = False
    def emit(event, data=None):
        nonlocal seq, broken
        if data is not None and not isinstance(data, dict):
            broken = True
            raise TypeError("event data must be a dict or None")
        seq += 1
        try:
            _write({"type":"event", "id":_id(), "trace_id":trace, "scope_id":root, "seq":seq, "name":event, "kind":"emit", "data":data, "src":_src()})
        except BaseException:
            broken = True
            raise
    complete = False
    try:
        yield emit
        complete = True
    finally:
        _write({"type":"close", "trace_id":trace, "scope_id":root, "complete":complete and not broken, "pending_async":0})
