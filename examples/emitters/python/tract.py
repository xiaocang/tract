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
# Reentrant so a scope that holds it can still take a fresh id and append.
_lock = threading.RLock()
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
    # Take the sequence number under the lock: two threads must never share an id.
    with _lock:
        global _seq
        _seq += 1
        return f"{_run}-{_seq}"

if _path:
    open(_path, "w", encoding="utf-8").close()  # one fresh session per process
    _write({"type":"meta", "spec":"tract-evidence/0.1", "run_id":_run, "sdk":"tract-python/0.1", "ts":time.time_ns()})

class Spawned:
    """A recorded launch: emit() records work that names it as the parent."""

    __slots__ = ("id", "_emit", "_finish")

    def __init__(self, id, emit, finish):
        self.id = id
        self._emit = emit
        self._finish = finish

    def emit(self, event, data=None):
        self._emit(event, data)

    def finish(self):
        self._finish()


@contextlib.contextmanager
def async_scope(name):
    """Yield (emit, spawn) and write close on every exit.

    spawn(name) records a launch and returns a handle. Until every handle is
    finished the close reports the outstanding work, so the scope is never
    written as a reliable close.
    """
    if not _path:
        handle = Spawned("", lambda event, data=None: None, lambda: None)
        yield (lambda event, data=None: None), (lambda spawn_name: handle)
        return
    root = _id(); trace = _run; seq = 1
    # One lock orders every state change with its record: the closed flag, the
    # outstanding count and the writes they describe can never interleave.
    state = threading.RLock()
    _write({"type":"event", "id":root, "trace_id":trace, "scope_id":root, "seq":seq, "name":name, "kind":"scope", "src":_src()})
    broken = False
    closed = False
    pending = 0

    def emit(event, data=None, parent=None):
        nonlocal seq, broken
        with state:
            if closed:
                return
            if data is not None and not isinstance(data, dict):
                broken = True
                raise TypeError("event data must be a dict or None")
            seq += 1
            record = {"type":"event", "id":_id(), "trace_id":trace, "scope_id":root, "seq":seq, "name":event, "kind":"emit", "data":data, "src":_src()}
            if parent is not None:
                record["parent_id"] = parent
            try:
                _write(record)
            except BaseException:
                broken = True
                raise

    def spawn(spawn_name):
        nonlocal seq, pending, broken
        with state:
            if closed:
                return Spawned("", lambda event, data=None: None, lambda: None)
            seq += 1
            launch = _id()
            try:
                _write({"type":"event", "id":launch, "trace_id":trace, "scope_id":root, "seq":seq, "name":spawn_name, "kind":"spawn", "src":_src()})
            except BaseException:
                broken = True
                raise
            pending += 1
        finished = False

        def finish():
            nonlocal pending, finished
            with state:
                if finished or closed:
                    return
                finished = True
                pending -= 1

        return Spawned(launch, lambda event, data=None: emit(event, data, launch), finish)

    complete = False
    try:
        yield emit, spawn
        complete = True
    finally:
        with state:
            closed = True
            _write({"type":"close", "trace_id":trace, "scope_id":root, "complete":complete and not broken and pending == 0, "pending_async":pending})


@contextlib.contextmanager
def scope(name):
    """Yield an emit(name, data) function and write close on every exit."""
    with async_scope(name) as (emit, _spawn):
        yield emit
