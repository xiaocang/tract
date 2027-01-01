#!/usr/bin/env python3
"""Strict black-box verifier for the Tract Emitter TCK.

The verifier decodes raw JSONL without Python's permissive JSON shortcuts,
checks the wire shape of one evidence session, applies the per-case
expectations, and runs the real `tract check` binary with
`--format json --src-hygiene strict`.

Standard library only. Imported by run.py and the selftest.
"""

from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path

TCK_ROOT = Path(__file__).resolve().parent
REPO_ROOT = TCK_ROOT.parent.parent

ERR_KEYS = {"type", "message"}
ERR_TYPE_MAX = 128
ERR_MESSAGE_MAX = 200


class VerifyError(Exception):
    """One expectation failed; the message names the broken invariant."""


def fail(message: str) -> None:
    raise VerifyError(message)


def strict_loads(text: str):
    """Decode one JSON value, rejecting duplicate keys and non-JSON constants."""

    def no_duplicates(pairs):
        obj = {}
        for key, value in pairs:
            if key in obj:
                fail(f"duplicate JSON key {key!r}")
            obj[key] = value
        return obj

    def no_constants(name):
        fail(f"non-JSON constant {name}")

    try:
        return json.loads(text, object_pairs_hook=no_duplicates, parse_constant=no_constants)
    except json.JSONDecodeError as exc:
        fail(f"invalid JSON: {exc}")


def _is_int(value) -> bool:
    return type(value) is int


def _is_number(value) -> bool:
    return type(value) in (int, float)


def _is_str(value) -> bool:
    return type(value) is str


def _is_bool(value) -> bool:
    return type(value) is bool


def strict_equal(actual, expected) -> bool:
    """Equality that never lets bool stand in for a number."""
    if type(expected) is bool or type(actual) is bool:
        return type(actual) is type(expected) and actual == expected
    if _is_number(expected) or _is_number(actual):
        return _is_number(actual) and _is_number(expected) and actual == expected
    if expected is None:
        return actual is None
    if isinstance(expected, list):
        return (
            isinstance(actual, list)
            and len(actual) == len(expected)
            and all(strict_equal(a, e) for a, e in zip(actual, expected))
        )
    if isinstance(expected, dict):
        return (
            isinstance(actual, dict)
            and set(actual) == set(expected)
            and all(strict_equal(actual[k], expected[k]) for k in expected)
        )
    return type(actual) is type(expected) and actual == expected


class Record:
    __slots__ = ("line", "obj")

    def __init__(self, line: int, obj: dict):
        self.line = line
        self.obj = obj


class Scope:
    def __init__(self, scope_id: str):
        self.scope_id = scope_id
        self.events: list[Record] = []
        self.close: Record | None = None
        self.root: Record | None = None

    @property
    def name(self) -> str:
        return self.root.obj["name"] if self.root else ""

    def event_names(self) -> dict[str, int]:
        counts: dict[str, int] = {}
        for rec in self.events:
            name = rec.obj["name"]
            counts[name] = counts.get(name, 0) + 1
        return counts


class Session:
    def __init__(self, records: list[Record], raw: bytes):
        self.records = records
        self.raw = raw
        self.meta: dict | None = None
        self.scopes: dict[str, Scope] = {}
        self.events: list[Record] = []
        self.closes: list[Record] = []

    def roots(self) -> list[Scope]:
        return [s for s in self.scopes.values() if s.root is not None]

    def scope_by_name(self, name: str) -> list[Scope]:
        return [s for s in self.scopes.values() if s.root is not None and s.root.obj["name"] == name]

    def all_events(self, name: str | None = None) -> list[Record]:
        return [r for r in self.events if name is None or r.obj["name"] == name]


def read_evidence(path: Path, check_encoding: bool = True) -> Session:
    raw = path.read_bytes()
    if check_encoding:
        if raw.startswith(b"\xef\xbb\xbf"):
            fail("evidence starts with a UTF-8 BOM")
        if b"\r" in raw:
            fail("evidence contains CR bytes")
        if not raw.endswith(b"\n"):
            fail("evidence does not end with LF")
        if raw.endswith(b"\n\n"):
            fail("evidence ends with a blank line")
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        fail(f"evidence is not valid UTF-8: {exc}")
    lines = text.split("\n")
    if lines and lines[-1] == "":
        lines = lines[:-1]
    records: list[Record] = []
    for number, line in enumerate(lines, start=1):
        if line == "":
            fail(f"blank line at {number}")
        obj = strict_loads(line)
        if not isinstance(obj, dict):
            fail(f"line {number} is not a JSON object")
        records.append(Record(number, obj))
    return validate_wire(records, raw)


def validate_wire(records: list[Record], raw: bytes) -> Session:
    if not records:
        fail("evidence has no records")
    session = Session(records, raw)
    meta_count = 0
    seen_ids: dict[str, int] = {}
    for index, rec in enumerate(records):
        obj = rec.obj
        kind = obj.get("type")
        if kind == "meta":
            meta_count += 1
            if index != 0:
                fail(f"line {rec.line}: meta record is not the first record")
            if meta_count > 1:
                fail(f"line {rec.line}: more than one meta record")
            if obj.get("spec") != "tract-evidence/0.1":
                fail(f"line {rec.line}: meta.spec is not tract-evidence/0.1")
            if not _is_str(obj.get("run_id")) or obj["run_id"] == "":
                fail(f"line {rec.line}: meta.run_id must be a non-empty string")
            if not _is_str(obj.get("sdk")):
                fail(f"line {rec.line}: meta.sdk must be a string")
            if not _is_int(obj.get("ts")):
                fail(f"line {rec.line}: meta.ts must be a JSON integer")
            degraded = obj.get("degraded")
            if degraded is not None:
                if not isinstance(degraded, list) or not all(_is_str(x) for x in degraded):
                    fail(f"line {rec.line}: meta.degraded must be an array of strings")
            session.meta = obj
        elif kind == "event":
            for field in ("id", "trace_id", "scope_id", "name"):
                if not _is_str(obj.get(field)):
                    fail(f"line {rec.line}: event.{field} must be a string")
            if obj["id"] == "":
                fail(f"line {rec.line}: event.id must be non-empty")
            if not _is_int(obj.get("seq")):
                fail(f"line {rec.line}: event.seq must be a JSON integer")
            if obj.get("kind") not in ("scope", "emit", "spawn"):
                fail(f"line {rec.line}: event.kind must be scope, emit or spawn")
            if "parent_id" in obj and obj["parent_id"] is not None and not _is_str(obj["parent_id"]):
                fail(f"line {rec.line}: event.parent_id must be a string")
            for field in ("data", "err"):
                if field in obj and obj[field] is not None and not isinstance(obj[field], dict):
                    fail(f"line {rec.line}: event.{field} must be an object or null")
            if "src" in obj and obj["src"] is not None:
                validate_src(obj["src"], rec.line)
            if obj["id"] in seen_ids:
                fail(f"line {rec.line}: duplicate event id {obj['id']!r} (first at line {seen_ids[obj['id']]})")
            seen_ids[obj["id"]] = rec.line
            session.events.append(rec)
            scope = session.scopes.setdefault(obj["scope_id"], Scope(obj["scope_id"]))
            scope.events.append(rec)
            if obj["kind"] == "scope" and obj["id"] == obj["scope_id"]:
                if scope.root is not None:
                    fail(f"line {rec.line}: second scope root for scope {obj['scope_id']!r}")
                scope.root = rec
        elif kind == "close":
            for field in ("trace_id", "scope_id"):
                if not _is_str(obj.get(field)):
                    fail(f"line {rec.line}: close.{field} must be a string")
            if not _is_bool(obj.get("complete")):
                fail(f"line {rec.line}: close.complete must be a boolean")
            if not _is_int(obj.get("pending_async")) or obj["pending_async"] < 0:
                fail(f"line {rec.line}: close.pending_async must be a non-negative integer")
            if "err" in obj and obj["err"] is not None and not isinstance(obj["err"], dict):
                fail(f"line {rec.line}: close.err must be an object or null")
            session.closes.append(rec)
            scope = session.scopes.setdefault(obj["scope_id"], Scope(obj["scope_id"]))
            if scope.close is not None:
                fail(f"line {rec.line}: second close for scope {obj['scope_id']!r}")
            if scope.events and scope.events[-1].line > rec.line:
                fail(f"line {rec.line}: close precedes an event of scope {obj['scope_id']!r}")
            scope.close = rec
        else:
            fail(f"line {rec.line}: unknown record type {kind!r}")
    if meta_count != 1:
        fail(f"evidence has {meta_count} meta records, want exactly 1")
    for scope_id, scope in session.scopes.items():
        if scope.events and scope.root is None:
            fail(f"scope {scope_id!r} has events but no root event (kind=scope, id=scope_id)")
        if scope.root is not None and scope.root.obj["seq"] != 1:
            fail(f"scope {scope_id!r} root seq is {scope.root.obj['seq']}, want 1")
        traces = {r.obj["trace_id"] for r in scope.events}
        if scope.close is not None:
            traces.add(scope.close.obj["trace_id"])
        if len(traces) > 1:
            fail(f"scope {scope_id!r} mixes trace_ids {sorted(traces)}")
        seqs = [r.obj["seq"] for r in scope.events]
        if any(b <= a for a, b in zip(seqs, seqs[1:])):
            fail(f"scope {scope_id!r} seq is not strictly increasing in file order: {seqs}")
        if scope.close is not None and scope.events:
            last_event_line = max(r.line for r in scope.events)
            if last_event_line > scope.close.line:
                fail(f"scope {scope_id!r} has an event after its close record")
    return session


def validate_src(src, line: int) -> None:
    if not isinstance(src, dict):
        fail(f"line {line}: event.src must be an object")
    for field in ("file", "func"):
        if field in src and src[field] is not None and not _is_str(src[field]):
            fail(f"line {line}: event.src.{field} must be a string")
    if "line" in src and src["line"] is not None:
        if not _is_int(src["line"]) or src["line"] < 0:
            fail(f"line {line}: event.src.line must be a non-negative integer")
    if "stack" in src and src["stack"] is not None:
        if not isinstance(src["stack"], list) or not all(isinstance(f, dict) for f in src["stack"]):
            fail(f"line {line}: event.src.stack must be an array of objects")
    if "stack_truncated" in src and src["stack_truncated"] is not None and not _is_bool(src["stack_truncated"]):
        fail(f"line {line}: event.src.stack_truncated must be a boolean")


def check_src_portable(file: str, where: str) -> None:
    if file == "":
        return
    if file.strip() != file:
        fail(f"{where}: src.file has surrounding whitespace")
    if "\\" in file:
        fail(f"{where}: src.file contains a backslash: {file!r}")
    if file.startswith("/") or (len(file) >= 2 and file[1] == ":" and file[0].isalpha()):
        fail(f"{where}: src.file is absolute: {file!r}")
    if any(part in (".", "..") for part in file.split("/")):
        fail(f"{where}: src.file contains a . or .. segment: {file!r}")


def check_close_err(err, where: str) -> None:
    if not isinstance(err, dict):
        fail(f"{where}: close.err must be an object")
    extra = set(err) - ERR_KEYS
    if extra:
        fail(f"{where}: close.err has unexpected keys {sorted(extra)}")
    if "type" not in err or not _is_str(err["type"]) or err["type"] == "":
        fail(f"{where}: close.err.type must be a non-empty string")
    if len(err["type"]) > ERR_TYPE_MAX:
        fail(f"{where}: close.err.type is longer than {ERR_TYPE_MAX} characters")
    if "message" in err:
        message = err["message"]
        if not _is_str(message):
            fail(f"{where}: close.err.message must be a string")
        if "\n" in message or "\r" in message:
            fail(f"{where}: close.err.message is not single-line")
        if len(message) > ERR_MESSAGE_MAX:
            fail(f"{where}: close.err.message is longer than {ERR_MESSAGE_MAX} characters")


def check_src(session: Session, src_spec: dict, source_root: Path) -> None:
    emit_events = [r for r in session.events if r.obj["kind"] == "emit"]
    if src_spec.get("require_file_exists"):
        prefix = src_spec.get("prefix", "")
        for rec in emit_events:
            src = rec.obj.get("src")
            if not isinstance(src, dict) or not _is_str(src.get("file")) or src.get("file") == "":
                fail(f"line {rec.line}: emit event has no src.file")
            file = src["file"]
            check_src_portable(file, f"line {rec.line}")
            if prefix and not file.startswith(prefix):
                fail(f"line {rec.line}: src.file {file!r} does not start with {prefix!r}")
            target = (source_root / file).resolve()
            try:
                target.relative_to(source_root.resolve())
            except ValueError:
                fail(f"line {rec.line}: src.file escapes the source root: {file!r}")
            if not target.is_file():
                fail(f"line {rec.line}: src.file does not exist under the checkout root: {file!r}")
    deny = src_spec.get("deny_func_substrings") or []
    for rec in emit_events:
        src = rec.obj.get("src")
        if not isinstance(src, dict) or not _is_str(src.get("func")) or src.get("func") == "":
            fail(f"line {rec.line}: emit event has no src.func")
        func = src["func"]
        for token in deny:
            if token in func:
                fail(f"line {rec.line}: src.func contains compiler state-machine noise {token!r}: {func!r}")


def check_scope_expectations(session: Session, scopes_spec: list[dict], spawn_names: set[str] | None = None) -> None:
    spawn_names = spawn_names or set()
    for spec in scopes_spec:
        name = spec["name"]
        found = session.scope_by_name(name)
        if len(found) != spec.get("count", 1):
            fail(f"scope {name!r}: found {len(found)} scopes, want {spec.get('count', 1)}")
        for scope in found:
            for rec in scope.events:
                event_name = rec.obj["name"]
                if event_name == name:
                    want_kind = "scope"
                elif event_name in spawn_names:
                    want_kind = "spawn"
                else:
                    want_kind = "emit"
                if rec.obj["kind"] != want_kind:
                    fail(
                        f"line {rec.line}: event {event_name!r} has kind {rec.obj['kind']!r}, "
                        f"want {want_kind!r}"
                    )
            if "events" in spec:
                actual = scope.event_names()
                if actual != spec["events"]:
                    fail(f"scope {name!r}: events {actual} != expected {spec['events']}")
            if "complete" in spec:
                if scope.close is None:
                    fail(f"scope {name!r}: missing close record")
                if scope.close.obj["complete"] is not spec["complete"]:
                    fail(f"scope {name!r}: close.complete={scope.close.obj['complete']}, want {spec['complete']}")
            if "pending_async" in spec:
                if scope.close is None:
                    fail(f"scope {name!r}: missing close record")
                if scope.close.obj["pending_async"] != spec["pending_async"]:
                    fail(
                        f"scope {name!r}: close.pending_async={scope.close.obj['pending_async']}, "
                        f"want {spec['pending_async']}"
                    )
            if spec.get("err") == "shape":
                if scope.close is None:
                    fail(f"scope {name!r}: missing close record")
                check_close_err(scope.close.obj.get("err"), f"scope {name!r}")
            elif spec.get("err") == "absent":
                if scope.close is not None and scope.close.obj.get("err") is not None:
                    fail(f"scope {name!r}: close.err must be absent")


def check_data(session: Session, data_spec: dict) -> None:
    name = data_spec["event"]
    events = session.all_events(name)
    if len(events) != 1:
        fail(f"event {name!r}: found {len(events)} occurrences, want 1")
    data = events[0].obj.get("data")
    if not isinstance(data, dict):
        fail(f"event {name!r}: data is not an object")
    for path, want in data_spec["fields"].items():
        parts = path.split(".")
        node = data
        present = True
        for part in parts:
            if not isinstance(node, dict) or part not in node:
                present = False
                break
            node = node[part]
        if want.get("absent"):
            if present:
                fail(f"event {name!r}: field {path!r} must be absent")
            continue
        if not present:
            fail(f"event {name!r}: field {path!r} is missing")
        kind = want["type"]
        if kind == "null":
            ok = node is None
        elif kind == "number":
            ok = _is_number(node)
        elif kind == "bool":
            ok = _is_bool(node)
        elif kind == "string":
            ok = _is_str(node)
        elif kind == "list":
            ok = isinstance(node, list)
        elif kind == "object":
            ok = isinstance(node, dict)
        else:
            fail(f"unknown data type expectation {kind!r}")
        if not ok:
            fail(f"event {name!r}: field {path!r} has type {type(node).__name__}, want {kind}")
        if "value" in want and not strict_equal(node, want["value"]):
            fail(f"event {name!r}: field {path!r} is {node!r}, want {want['value']!r}")


def check_samples(session: Session, sample_spec: dict) -> None:
    name = sample_spec["event"]
    field = sample_spec["field"]
    events = session.all_events(name)
    values = []
    for rec in events:
        data = rec.obj.get("data")
        if not isinstance(data, dict) or field not in data:
            fail(f"line {rec.line}: sample event {name!r} has no data.{field}")
        value = data[field]
        if not _is_number(value):
            fail(f"line {rec.line}: sample {name}.{field} is not a JSON number: {value!r}")
        values.append(value)
    want = sample_spec["values"]
    if len(values) != len(want) or any(not strict_equal(a, e) for a, e in zip(values, want)):
        fail(f"samples {name}.{field}: got {values}, want {want}")


def check_tags(session: Session, tag_spec: dict) -> None:
    event_name = tag_spec["event"]
    field = tag_spec["field"]
    wanted = tag_spec["values"]
    same_events = tag_spec.get("same_tag_events", [])
    scopes = session.roots()
    seen_tags = []
    for scope in scopes:
        tag_values = set()
        for rec in scope.events:
            obj = rec.obj
            if obj["name"] == event_name or obj["name"] in same_events:
                data = obj.get("data")
                if not isinstance(data, dict) or field not in data:
                    fail(f"line {rec.line}: event {obj['name']!r} has no data.{field}")
                value = data[field]
                if not _is_number(value):
                    fail(f"line {rec.line}: tag {obj['name']}.{field} is not a number: {value!r}")
                tag_values.add(value)
        if len(tag_values) != 1:
            fail(f"scope {scope.scope_id!r}: inconsistent tag values {sorted(tag_values)}")
        seen_tags.append(tag_values.pop())
    if sorted(seen_tags) != sorted(wanted):
        fail(f"scope tags {seen_tags} != expected {wanted}")


def check_lineage(session: Session, lineage_spec: dict) -> None:
    spawn_name = lineage_spec["spawn"]
    target_name = lineage_spec["target"]
    spawns = session.all_events(spawn_name)
    for rec in spawns:
        if rec.obj["kind"] != "spawn":
            fail(f"line {rec.line}: {spawn_name!r} must be kind spawn, got {rec.obj['kind']!r}")
    targets = session.all_events(target_name)
    if len(targets) != lineage_spec["count"]:
        fail(f"target {target_name!r}: found {len(targets)} occurrences, want {lineage_spec['count']}")
    spawn_ids = {r.obj["id"] for r in spawns}
    for rec in targets:
        parent = rec.obj.get("parent_id")
        if lineage_spec.get("parents_match_spawn") and parent not in spawn_ids:
            fail(f"line {rec.line}: target parent_id {parent!r} is not a recorded {spawn_name!r} spawn")
        if parent is not None and rec.obj["scope_id"] not in {s.obj["scope_id"] for s in spawns if s.obj["id"] == parent}:
            fail(f"line {rec.line}: target parent is in a different scope")


def run_check(tract_bin: str, contract: Path, evidence: Path, cwd: Path) -> tuple[int, str, str]:
    cmd = [
        tract_bin,
        "check",
        str(contract),
        str(evidence),
        "--format",
        "json",
        "--src-hygiene",
        "strict",
    ]
    proc = subprocess.run(cmd, cwd=str(cwd), capture_output=True, text=True, timeout=120)
    return proc.returncode, proc.stdout, proc.stderr


def check_report(session: Session, tract_bin: str, contract: Path, evidence: Path, spec: dict, workdir: Path) -> None:
    code, stdout, stderr = run_check(tract_bin, contract, evidence, workdir)
    want_exit = spec["exit"]
    if code != want_exit:
        fail(f"tract check exit {code}, want {want_exit}; stderr: {stderr.strip()[:400]}")
    if want_exit == 3:
        if stdout.strip() != "":
            fail("tract check exit 3 must not write a JSON document")
        for needle in spec.get("stderr_contains", []):
            if needle not in stderr:
                fail(f"tract check stderr missing {needle!r}: {stderr.strip()[:400]}")
        return
    if stdout.strip() == "":
        fail("tract check wrote no JSON document")
    doc = strict_loads(stdout)
    if doc.get("spec") != "tract-check/0.1":
        fail("check report spec is not tract-check/0.1")
    if doc.get("code") != code:
        fail(f"check report code {doc.get('code')} != process exit {code}")
    evidence_reports = doc.get("evidence")
    if not isinstance(evidence_reports, list) or len(evidence_reports) != 1:
        fail("check report must contain exactly one evidence entry")
    report = evidence_reports[0]
    if report.get("code") != code:
        fail("check report evidence code does not match process exit")
    if "scope_count" in spec and report.get("scopes") != spec["scope_count"]:
        fail(f"check report scopes {report.get('scopes')} != expected {spec['scope_count']}")
    if "missing_closure" in spec:
        missing = report.get("missing_closure", [])
        if len(missing) != spec["missing_closure"]:
            fail(f"check report missing_closure has {len(missing)} entries, want {spec['missing_closure']}")
    rules = report.get("rules", [])
    by_id = {r["id"]: r for r in rules}
    want_rules = spec.get("rules", {})
    if set(by_id) != set(want_rules):
        fail(f"check report rule ids {sorted(by_id)} != expected {sorted(want_rules)}")
    for rule_id, want in want_rules.items():
        rule = by_id[rule_id]
        if "status" in want and rule.get("status") != want["status"]:
            fail(f"rule {rule_id}: status {rule.get('status')} != {want['status']}")
        scopes = rule.get("scopes") or []
        if "evaluated" in want:
            evaluated = [s for s in scopes if s.get("state") == "evaluated"]
            if len(evaluated) != want["evaluated"]:
                fail(f"rule {rule_id}: {len(evaluated)} evaluated scopes, want {want['evaluated']}")
            if len(scopes) != want["evaluated"]:
                fail(f"rule {rule_id}: {len(scopes)} scope outcomes, want {want['evaluated']}")
            if "status" in want:
                for outcome in evaluated:
                    if outcome.get("status") != want["status"]:
                        fail(f"rule {rule_id}: scope status {outcome.get('status')} != {want['status']}")
        if want.get("all_scopes_evaluated"):
            roots = {s.scope_id for s in session.roots()}
            got = {s.get("scope_id") for s in scopes}
            if got != roots:
                fail(f"rule {rule_id}: evaluated scope ids {sorted(got)} != roots {sorted(roots)}")
            for outcome in scopes:
                if outcome.get("state") != "evaluated":
                    fail(f"rule {rule_id}: scope {outcome.get('scope_id')!r} state {outcome.get('state')!r}")
                if "status" in want and outcome.get("status") != want["status"]:
                    fail(f"rule {rule_id}: scope status {outcome.get('status')} != {want['status']}")
        if "diagnostics" in want:
            codes = sorted({d.get("code") for d in rule.get("diagnostics", [])})
            if codes != sorted(want["diagnostics"]):
                fail(f"rule {rule_id}: diagnostics {codes} != expected {sorted(want['diagnostics'])}")
        if "diagnostics_contains" in want:
            codes = {d.get("code") for d in rule.get("diagnostics", [])}
            for code in want["diagnostics_contains"]:
                if code not in codes:
                    fail(f"rule {rule_id}: diagnostics {sorted(codes)} lack {code}")
        if "diagnostics_any" in want:
            codes = {d.get("code") for d in rule.get("diagnostics", [])}
            if not codes & set(want["diagnostics_any"]):
                fail(f"rule {rule_id}: diagnostics {sorted(codes)} match none of {want['diagnostics_any']}")


def verify_variant(
    case: str,
    variant: str,
    evidence: Path | None,
    expectations: dict,
    tract_bin: str,
    contract: Path,
    source_root: Path,
    workdir: Path,
    extra_forbidden: list[str] | None = None,
) -> None:
    """Apply one variant's expectations to the evidence the driver produced."""
    spec = expectations["variants"][variant]
    if spec.get("evidence", "present") == "absent":
        if evidence is not None and evidence.exists():
            fail(f"evidence file {evidence} exists, want absent")
        return
    if evidence is None or not evidence.exists():
        fail(f"evidence file {evidence} is missing")
    session = read_evidence(evidence, check_encoding=spec.get("encoding", True))
    meta_spec = spec.get("meta", {"count": 1})
    if "degraded" in meta_spec:
        got = session.meta.get("degraded")
        if got is None:
            got = []
        if got != meta_spec["degraded"]:
            fail(f"meta.degraded {got} != expected {meta_spec['degraded']}")
    if "scopes" in spec:
        lineage = spec.get("lineage") or {}
        spawn_names = {lineage["spawn"]} if isinstance(lineage.get("spawn"), str) else set()
        check_scope_expectations(session, spec["scopes"], spawn_names)
    if "events_absent" in spec:
        for name in spec["events_absent"]:
            if session.all_events(name):
                fail(f"event {name!r} must be absent")
    if spec.get("all_roots_before_first_close"):
        if not session.closes:
            fail("no close record to compare with scope roots")
        first_close = min(r.line for r in session.closes)
        for scope in session.roots():
            if scope.root.line > first_close:
                fail(f"scope {scope.name!r} root appears after the first close record")
    if spec.get("all_first_events_before_first_close"):
        if not session.closes:
            fail("no close record to compare with scope first events")
        first_close = min(r.line for r in session.closes)
        for scope in session.roots():
            first_event = min((r.line for r in scope.events if r.obj["kind"] != "scope"), default=None)
            if first_event is None:
                fail(f"scope {scope.name!r} has no business event before the first close record")
            if first_event > first_close:
                fail(
                    f"scope {scope.name!r} first business event is on line {first_event}, "
                    f"after the first close record on line {first_close}"
                )
    if "src" in spec:
        check_src(session, spec["src"], source_root)
    if "data" in spec:
        check_data(session, spec["data"])
    if "samples" in spec:
        check_samples(session, spec["samples"])
    if "tags" in spec:
        check_tags(session, spec["tags"])
    if "lineage" in spec:
        check_lineage(session, spec["lineage"])
    if extra_forbidden:
        text = session.raw.decode("utf-8")
        for needle in extra_forbidden:
            if needle and needle in text:
                fail(f"evidence leaks a forbidden absolute path {needle!r}")
    if spec.get("mode") == "root-outside":
        check_root_outside(session, spec, tract_bin, contract, evidence, workdir)
        return
    if "check" in spec:
        check_report(session, tract_bin, contract, evidence, spec["check"], workdir)


def check_root_outside(session: Session, spec: dict, tract_bin: str, contract: Path, evidence: Path, workdir: Path) -> None:
    """TCK-03 root-outside: fail closed without leaking a path."""
    for rec in session.events:
        src = rec.obj.get("src")
        if isinstance(src, dict) and isinstance(src.get("file"), str) and src["file"] != "":
            check_src_portable(src["file"], f"line {rec.line}")
            fail(f"line {rec.line}: source outside the root must not be recorded as src.file {src['file']!r}")
    roots = session.roots()
    if not roots:
        if session.events or session.closes:
            fail("root-outside: no scope root but events or closes exist")
        check_report(
            session,
            tract_bin,
            contract,
            evidence,
            {
                "exit": 2,
                "scope_count": 0,
                "missing_closure": 0,
                "rules": {"flow_complete": {"status": "INSUF", "evaluated": 0, "diagnostics": ["SCOPE_ABSENT"]}},
            },
            workdir,
        )
        return
    if len(roots) != 1 or roots[0].name != "tck03.scope":
        fail("root-outside: unexpected scope set")
    scope = roots[0]
    emits = [r for r in scope.events if r.obj["kind"] == "emit"]
    for rec in emits:
        src = rec.obj.get("src")
        if isinstance(src, dict) and isinstance(src.get("file"), str) and src["file"] != "":
            fail(f"root-outside: emit recorded with src.file {src['file']!r} although the source is outside the root")
    if scope.close is None:
        fail("root-outside: incomplete scope has no close")
    if scope.close.obj["complete"] is not False:
        fail("root-outside: close.complete must be false")
    if scope.close.obj["pending_async"] != 0:
        fail("root-outside: close.pending_async must be 0")
    check_close_err(scope.close.obj.get("err"), "root-outside close")
    check_report(
        session,
        tract_bin,
        contract,
        evidence,
        {
            "exit": 2,
            "scope_count": 1,
            "missing_closure": 0,
            "rules": {
                "flow_complete": {
                    "status": "INSUF",
                    "diagnostics_any": ["CLOSURE_UNRELIABLE", "EXPR_UNEVALUABLE"],
                }
            },
        },
        workdir,
    )


def main() -> int:
    print("verify_evidence.py is a library; run run.py or the selftest instead.", file=sys.stderr)
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
