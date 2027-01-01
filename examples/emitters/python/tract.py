"""Minimal stdlib-only tract-evidence/0.1 collector; copy this file into your project.

Set TRACT_EVIDENCE before import to write one UTF-8/LF session. Set
TRACT_SOURCE_ROOT to override discovery of the checkout from the scope caller
and its nearest .git marker. Recorded sources must exist within that root.
Event data accepts string-keyed dictionaries, lists and JSON scalars. Invalid observations
leave an incomplete scope without raising into the application. An exception
from the scope body propagates unchanged, with only its type in close.err.
"""
import contextlib
import inspect
import json
import os
import pathlib
import threading
import time
import uuid


_path = os.environ.get("TRACT_EVIDENCE", "")
_source_root = None
_lock = threading.Lock()
_seq = 0
_run = uuid.uuid4().hex if _path else ""


def _json_value(value):
    kind = type(value)
    if issubclass(kind, dict):
        result = {}
        for key, item in dict.items(value):
            if type(key) is not str:
                raise ValueError("JSON object keys must be strings")
            result[key] = _json_value(item)
        return result
    if kind is list:
        return [_json_value(item) for item in value]
    if value is None or kind is str or kind is bool or kind is int or kind is float:
        return value
    raise ValueError("value has no native JSON representation")


def _write(record, mode="a"):
    text = json.dumps(record, separators=(",", ":"), ensure_ascii=False, allow_nan=False)
    # Encode before opening the file so invalid Unicode cannot leave a partial line.
    line = (text + "\n").encode("utf-8")
    with _lock, open(_path, mode + "b") as f:
        f.write(line)


class _SourceError(ValueError):
    pass


def _caller():
    frame = inspect.currentframe()
    try:
        while frame is not None:
            if frame.f_globals is not globals() and frame.f_globals is not vars(contextlib):
                file = pathlib.Path(frame.f_code.co_filename)
                if file.is_absolute() and file.is_file():
                    return file.resolve(strict=True), frame.f_lineno, frame.f_code.co_name
                break
            frame = frame.f_back
    finally:
        del frame
    raise _SourceError("source file is unavailable")


def _checkout(file):
    if _source_root is not None:
        return _source_root.resolve(strict=True)
    for directory in file.parents:
        marker = directory / ".git"
        if marker.is_dir() or marker.is_file():
            return directory
    raise _SourceError("source checkout is unavailable")


def _src(caller, root):
    file, line, function = caller
    relative = file.relative_to(root).as_posix()
    if relative != relative.strip() or "\\" in relative or pathlib.PureWindowsPath(relative).drive:
        raise _SourceError("source path is not portable")
    return {"file": relative, "line": line, "func": function}


def _error(exc):
    # Avoid invoking application __str__ or inspecting exception attributes.
    name = type.__dict__["__name__"].__get__(type(exc), type)
    return {"type": name if len(name) <= 128 and name.isidentifier() else "Exception"}


def _id():
    with _lock:
        global _seq
        _seq += 1
        return f"{_run}-{_seq}"


if _path:
    try:
        _path = os.path.abspath(_path)
        root_setting = os.environ.get("TRACT_SOURCE_ROOT")
        if root_setting:
            _source_root = pathlib.Path(root_setting).absolute()
        _write({
            "type": "meta", "spec": "tract-evidence/0.1", "run_id": _run,
            "sdk": "tract-python/0.1", "ts": time.time_ns(),
        }, "w")
    except (OSError, ValueError):
        _path = ""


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


def _noop_emit(event, data=None):
    pass


def _noop_finish():
    pass


def _noop_spawn(spawn_name):
    return Spawned("", _noop_emit, _noop_finish)


@contextlib.contextmanager
def async_scope(name):
    """Yield (emit, spawn) and write close on every recorded scope exit.

    spawn(name) records a launch and returns a handle. Until every handle is
    finished the close reports the outstanding work, so the scope is never
    written as a reliable close.
    """
    if not _path:
        yield _noop_emit, _noop_spawn
        return

    root = _id()
    seq = 0

    def record(kind, event, caller, **fields):
        nonlocal seq
        if type(event) is not str or not event:
            raise ValueError("event name must be a non-empty string")
        seq += 1
        event_id = root if kind == "scope" else _id()
        _write({
            "type": "event", "id": event_id, "trace_id": _run, "scope_id": root,
            "seq": seq, "name": event, "kind": kind, "src": _src(caller, checkout),
            **fields,
        })
        return event_id

    try:
        caller = _caller()
        checkout = _checkout(caller[0])
        record("scope", name, caller)
    except Exception:
        # Without a valid root the checker cannot select a scope to evaluate.
        yield _noop_emit, _noop_spawn
        return

    # Order events, outstanding work, and the close for this scope.
    state = threading.Lock()
    error = None
    closed = False
    pending = 0

    def emit(event, data=None, parent=None):
        nonlocal error
        with state:
            if closed:
                return
            try:
                if data is not None and not issubclass(type(data), dict):
                    raise ValueError("event data must be a dict or None")
                fields = {"data": _json_value(data)}
                if parent is not None:
                    fields["parent_id"] = parent
                record("emit", event, _caller(), **fields)
            except Exception as exc:
                if error is None:
                    error = _error(exc)

    def spawn(spawn_name):
        nonlocal pending, error
        with state:
            if closed:
                return _noop_spawn(spawn_name)
            try:
                launch = record("spawn", spawn_name, _caller())
            except Exception as exc:
                if error is None:
                    error = _error(exc)
                return _noop_spawn(spawn_name)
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

    business_error = None
    try:
        yield emit, spawn
    except BaseException as exc:
        business_error = _error(exc)
        raise
    finally:
        with state:
            closed = True
            err = business_error or error
            close = {
                "type": "close", "trace_id": _run, "scope_id": root,
                "complete": err is None and pending == 0, "pending_async": pending,
            }
            if err is not None:
                close["err"] = err
            try:
                _write(close)
            except OSError:
                # An unwritable close leaves the scope open in the checker.
                pass


@contextlib.contextmanager
def scope(name):
    """Yield an emit(name, data) function and write close on every exit."""
    with async_scope(name) as (emit, _spawn):
        yield emit
