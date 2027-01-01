#!/usr/bin/env python3
"""Synthetic emitters and mutations for the Emitter TCK.

Every case has a synthetic golden evidence session that must pass the shared
verifier against the real `tract check` binary. Mutations then break one
property at a time and must be rejected, so the harness cannot go green on a
bad emitter.

Standard library only. Run through `run.py --selftest`.
"""

from __future__ import annotations

import json
import sys
import tempfile
from pathlib import Path

TCK_ROOT = Path(__file__).resolve().parent.parent
if str(TCK_ROOT) not in sys.path:
    sys.path.insert(0, str(TCK_ROOT))

import verify_evidence as ve  # noqa: E402

SRC_FILE = "conformance/emitter/drivers/selftest/synthetic.py"


def meta(run_id: str = "selftest-run", degraded=None) -> dict:
    record = {
        "type": "meta",
        "spec": "tract-evidence/0.1",
        "run_id": run_id,
        "sdk": "tck-selftest/0.1",
        "ts": 0,
    }
    if degraded is not None:
        record["degraded"] = degraded
    return record


def event(eid, trace, scope, seq, name, kind="emit", data=None, parent=None, src=True, func=None) -> dict:
    record = {
        "type": "event",
        "id": eid,
        "trace_id": trace,
        "scope_id": scope,
        "seq": seq,
        "name": name,
        "kind": kind,
    }
    if parent is not None:
        record["parent_id"] = parent
    if data is not None:
        record["data"] = data
    if src and kind == "emit":
        record["src"] = {"file": SRC_FILE, "line": 10 + seq, "func": func or "SyntheticEmitter"}
    return record


def close(trace, scope, complete=True, pending=0, err=None) -> dict:
    record = {
        "type": "close",
        "trace_id": trace,
        "scope_id": scope,
        "complete": complete,
        "pending_async": pending,
    }
    if err is not None:
        record["err"] = err
    return record


def dump(records) -> bytes:
    return ("\n".join(json.dumps(r, separators=(",", ":"), ensure_ascii=False) for r in records) + "\n").encode(
        "utf-8"
    )


def golden(case: str, variant: str):
    """Return the golden records for one (case, variant), or None for 01."""
    if case == "02":
        return [
            meta(),
            event("s2", "t2", "s2", 1, "tck02.scope", kind="scope", src=False),
            event("e2", "t2", "s2", 2, "tck02.marker", data={"which": "B"}),
            close("t2", "s2"),
        ]
    if case == "03":
        if variant == "root-outside":
            return None
        return [
            meta(),
            event("s3", "t3", "s3", 1, "tck03.scope", kind="scope", src=False),
            event("e31", "t3", "s3", 2, "tck03.start", data={"step": 1}, func="Tck03Run"),
            event("e32", "t3", "s3", 3, "tck03.nested", data={"step": 2}, func="Tck03Nested"),
            event("e33", "t3", "s3", 4, "tck03.async_done", data={"step": 3}, func="Tck03Async"),
            event("e34", "t3", "s3", 5, "tck03.done", data={"ok": True}, func="Tck03Run"),
            close("t3", "s3"),
        ]
    if case == "04":
        return [
            meta(),
            event("s4", "t4", "s4", 1, "tck04.scope", kind="scope", src=False),
            event("e4", "t4", "s4", 2, "tck04.before", data={"phase": "before"}),
            close("t4", "s4", complete=False, pending=0, err={"type": "ValueError", "message": "sentinel"}),
        ]
    if case == "05":
        values = {
            "null_field": None,
            "zero": 0,
            "false_field": False,
            "empty": "",
            "num": 42,
            "num_str": "42",
            "nested": {"a": 1, "b": [True, None, "x"]},
            "extra": "kept",
        }
        if variant == "values":
            data = values
            closing = close("t5", "s5")
            events = [event("e5", "t5", "s5", 2, "tck05.values", data=data)]
        elif variant == "missing":
            data = dict(values)
            del data["null_field"]
            closing = close("t5", "s5")
            events = [event("e5", "t5", "s5", 2, "tck05.values", data=data)]
        elif variant == "coerced":
            data = dict(values)
            data["num"] = "42"
            closing = close("t5", "s5")
            events = [event("e5", "t5", "s5", 2, "tck05.values", data=data)]
        elif variant == "unsupported":
            closing = close(
                "t5", "s5", complete=False, pending=0, err={"type": "ValueError", "message": "non-finite number"}
            )
            events = [event("e5a", "t5", "s5", 2, "tck05.after", data={"continued": True})]
        else:
            raise KeyError(variant)
        return [
            meta(),
            event("s5", "t5", "s5", 1, "tck05.scope", kind="scope", src=False),
            *events,
            closing,
        ]
    if case == "06":
        records = [meta()]
        for i in range(1, 5):
            records.append(event(f"s6{i}", f"t6{i}", f"s6{i}", 1, "tck06.scope", kind="scope", src=False))
        for name, seq in (("tck06.tag", 2), ("tck06.mid", 3), ("tck06.done", 4)):
            for i in range(1, 5):
                records.append(event(f"e6{i}{seq}", f"t6{i}", f"s6{i}", seq, name, data={"tag": i}))
        for i in range(4, 0, -1):
            records.append(close(f"t6{i}", f"s6{i}"))
        return records
    if case == "07":
        if variant == "finished":
            return [
                meta(),
                event("s7", "t7", "s7", 1, "tck07.scope", kind="scope", src=False),
                event("sp7", "t7", "s7", 2, "tck07.spawn", kind="spawn"),
                event("e7", "t7", "s7", 3, "tck07.work.done", data={"n": 1}, parent="sp7"),
                close("t7", "s7"),
            ]
        if variant == "pending":
            return [
                meta(),
                event("s7", "t7", "s7", 1, "tck07.scope", kind="scope", src=False),
                event("sp7a", "t7", "s7", 2, "tck07.spawn", kind="spawn"),
                event("e7", "t7", "s7", 3, "tck07.work.done", data={"n": 1}, parent="sp7a"),
                event("sp7b", "t7", "s7", 4, "tck07.spawn", kind="spawn"),
                close("t7", "s7", complete=False, pending=1),
            ]
        raise KeyError(variant)
    if case == "08":
        samples = {
            "bounded": [1, -2, 0, 2],
            "over-positive": [3, 1],
            "over-negative": [-3, 1],
            "zero-sample": [],
        }[variant]
        records = [meta(), event("s8", "t8", "s8", 1, "tck08.scope", kind="scope", src=False)]
        for index, delta in enumerate(samples, start=1):
            records.append(event(f"e8{index}", "t8", "s8", 1 + index, "tck08.frame", data={"delta": delta}))
        records.append(close("t8", "s8"))
        return records
    if case == "09":
        start = event("e9s", "t9", "s9", 2, "tck09.start", data={"phase": "start"})
        unrelated = event("e9u", "t9", "s9", 3, "tck09.unrelated", data={"ok": True})
        hook = event("e9h", "t9", "s9", 4, "tck09.hook", data={"mounted": True})
        forbidden = event("e9f", "t9", "s9", 5, "tck09.forbidden", data={"bad": True})
        if variant == "dependent":
            records = [meta(degraded=["tck09.hook"]), start, unrelated]
        elif variant == "observed-violation":
            records = [meta(degraded=["tck09.forbidden"]), start, unrelated, hook, forbidden]
        elif variant == "unrelated":
            records = [meta(degraded=["tck09.other"]), start, unrelated, hook]
        else:
            raise KeyError(variant)
        root = event("s9", "t9", "s9", 1, "tck09.scope", kind="scope", src=False)
        return [records[0], root, *records[1:], close("t9", "s9")]
    return None


GOLDEN_CASES = [
    ("02", "pair"),
    ("03", "nested"),
    ("03", "git-root"),
    ("03", "git-root-outside-cwd"),
    ("04", "sentinel"),
    ("05", "values"),
    ("05", "missing"),
    ("05", "coerced"),
    ("05", "unsupported"),
    ("06", "concurrent"),
    ("07", "finished"),
    ("07", "pending"),
    ("08", "bounded"),
    ("08", "over-positive"),
    ("08", "over-negative"),
    ("08", "zero-sample"),
    ("09", "dependent"),
    ("09", "observed-violation"),
    ("09", "unrelated"),
]


class Harness:
    def __init__(self, tract_bin: str, tmp: Path):
        self.tract_bin = tract_bin
        self.tmp = tmp
        self.source_root = tmp / "source_root"
        src = self.source_root / SRC_FILE
        src.parent.mkdir(parents=True, exist_ok=True)
        src.write_text("# synthetic selftest source\n", encoding="utf-8")
        self.workdir = tmp / "work"
        self.workdir.mkdir()
        self.expectations = {}
        for case in ("01", "02", "03", "04", "05", "06", "07", "08", "09"):
            self.expectations[case] = json.loads((TCK_ROOT / "expectations" / f"{case}.json").read_text("utf-8"))
        self._counter = 0

    def write(self, payload: bytes) -> Path:
        self._counter += 1
        path = self.tmp / f"evidence-{self._counter}.jsonl"
        path.write_bytes(payload)
        return path

    def verify(self, case: str, variant: str, payload: bytes) -> None:
        path = self.write(payload)
        exp = self.expectations[case]
        contract = TCK_ROOT / exp["contract"]
        ve.verify_variant(
            case,
            variant,
            path,
            exp,
            self.tract_bin,
            contract,
            self.source_root,
            self.workdir,
        )

    def verify_spec(self, case: str, spec: dict, payload: bytes) -> None:
        path = self.write(payload)
        exp = self.expectations[case]
        contract = TCK_ROOT / exp["contract"]
        ve.verify_variant(
            case,
            "step",
            path,
            {"variants": {"step": spec}},
            self.tract_bin,
            contract,
            self.source_root,
            self.workdir,
        )

    def cli(self, case: str, payload: bytes):
        path = self.write(payload)
        exp = self.expectations[case]
        contract = TCK_ROOT / exp["contract"]
        code, stdout, stderr = ve.run_check(self.tract_bin, contract, path, self.workdir)
        doc = None
        if stdout.strip():
            doc = json.loads(stdout)
        return code, doc, stderr


def expect_fail(harness: Harness, name: str, case: str, variant: str, payload: bytes, needle: str) -> None:
    try:
        harness.verify(case, variant, payload)
    except ve.VerifyError as exc:
        if needle not in str(exc):
            raise AssertionError(f"{name}: rejected but message {str(exc)!r} lacks {needle!r}")
        return
    raise AssertionError(f"{name}: harness accepted the mutation")


def expect_spec_fail(harness: Harness, name: str, case: str, spec: dict, payload: bytes, needle: str) -> None:
    try:
        harness.verify_spec(case, spec, payload)
    except ve.VerifyError as exc:
        if needle not in str(exc):
            raise AssertionError(f"{name}: rejected but message {str(exc)!r} lacks {needle!r}")
        return
    raise AssertionError(f"{name}: harness accepted the mutation")


def mutation_cases(harness: Harness) -> list[tuple[str, str, str, bytes, str]]:
    """Each entry is (name, case, variant, payload, expected failure substring)."""
    g = golden
    out: list[tuple[str, str, str, bytes, str]] = []

    # Encoding and framing.
    out.append(("bom", "03", "nested", b"\xef\xbb\xbf" + dump(g("03", "nested")), "BOM"))
    out.append(("crlf", "03", "nested", dump(g("03", "nested")).replace(b"\n", b"\r\n"), "CR bytes"))
    out.append(("no-trailing-lf", "03", "nested", dump(g("03", "nested")).rstrip(b"\n"), "end with LF"))
    two_meta = [meta(), meta(), *g("03", "nested")[1:]]
    out.append(("two-meta", "03", "nested", dump(two_meta), "meta"))

    # Strict JSON decoding.
    dup = dump(g("05", "values")).replace(b'"num":42', b'"num":42,"num":42', 1)
    out.append(("duplicate-json-key", "05", "values", dup, "duplicate JSON key"))
    nan = dump(g("05", "values")).replace(b'"num":42', b'"num":NaN', 1)
    out.append(("nan-constant", "05", "values", nan, "non-JSON constant"))

    # Wire structure.
    bad_seq = [dict(r) for r in g("03", "nested")]
    bad_seq[2]["seq"] = 1
    out.append(("seq-not-increasing", "03", "nested", dump(bad_seq), "seq is not strictly increasing"))
    dup_id = [dict(r) for r in g("03", "nested")]
    dup_id[3]["id"] = dup_id[2]["id"]
    out.append(("duplicate-event-id", "03", "nested", dump(dup_id), "duplicate event id"))
    no_close = g("04", "sentinel")[:-1]
    out.append(("no-close", "04", "sentinel", dump(no_close), "missing close record"))
    extra_close = [*g("04", "sentinel"), close("t4", "s4")]
    out.append(("extra-close", "04", "sentinel", dump(extra_close), "second close"))
    after_close = [*g("07", "finished"), event("late", "t7", "s7", 4, "tck07.work.done", data={"n": 2}, parent="sp7")]
    out.append(("event-after-close", "07", "finished", dump(after_close), "after its close"))

    # TCK-04 close.err and closure.
    no_err = [dict(r) for r in g("04", "sentinel")]
    no_err[-1] = close("t4", "s4", complete=False, pending=0)
    out.append(("close-without-err", "04", "sentinel", dump(no_err), "close.err"))
    extra_key = [dict(r) for r in g("04", "sentinel")]
    extra_key[-1] = close("t4", "s4", complete=False, err={"type": "E", "message": "m", "stack": "x"})
    out.append(("err-extra-key", "04", "sentinel", dump(extra_key), "unexpected keys"))
    newline = [dict(r) for r in g("04", "sentinel")]
    newline[-1] = close("t4", "s4", complete=False, err={"type": "E", "message": "line1\nline2"})
    out.append(("err-multiline", "04", "sentinel", dump(newline), "single-line"))
    long_msg = [dict(r) for r in g("04", "sentinel")]
    long_msg[-1] = close("t4", "s4", complete=False, err={"type": "E", "message": "x" * 201})
    out.append(("err-long-message", "04", "sentinel", dump(long_msg), "longer than 200"))
    flipped = [dict(r) for r in g("04", "sentinel")]
    flipped[-1] = close("t4", "s4", complete=True, pending=0, err={"type": "E"})
    out.append(("complete-true-false-pass", "04", "sentinel", dump(flipped), "close.complete=True"))

    # TCK-05 value fidelity.
    values_data = g("05", "values")[2]["data"]
    zero_bool = [dict(r) for r in g("05", "values")]
    zero_bool[2] = event("e5", "t5", "s5", 2, "tck05.values", data={**values_data, "zero": False})
    out.append(("zero-becomes-false", "05", "values", dump(zero_bool), "want number"))
    false_zero = [dict(r) for r in g("05", "values")]
    false_zero[2] = event("e5", "t5", "s5", 2, "tck05.values", data={**values_data, "false_field": 0})
    out.append(("false-becomes-zero", "05", "values", dump(false_zero), "want bool"))
    out.append(("missing-null-looks-like-values", "05", "values", dump(g("05", "missing")), "is missing"))
    out.append(("values-looks-like-missing", "05", "missing", dump(g("05", "values")), "must be absent"))
    out.append(("coerced-num-passes-values", "05", "values", dump(g("05", "coerced")), "want number"))

    # TCK-06 concurrency isolation.
    leak = [dict(r) for r in g("06", "concurrent")]
    for rec in leak:
        if rec.get("name") == "tck06.mid" and rec.get("scope_id") == "s61":
            rec["data"] = {"tag": 2}
    out.append(("tag-leak", "06", "concurrent", dump(leak), "tag"))
    dropped_scope = [r for r in g("06", "concurrent") if r.get("scope_id") != "s64"]
    out.append(("missing-scope", "06", "concurrent", dump(dropped_scope), "want 4"))
    serial = [meta()]
    for i in range(1, 5):
        serial.append(event(f"s6{i}", f"t6{i}", f"s6{i}", 1, "tck06.scope", kind="scope", src=False))
    for i in range(1, 5):
        serial.append(event(f"e6{i}2", f"t6{i}", f"s6{i}", 2, "tck06.tag", data={"tag": i}))
        serial.append(event(f"e6{i}3", f"t6{i}", f"s6{i}", 3, "tck06.mid", data={"tag": i}))
        serial.append(event(f"e6{i}4", f"t6{i}", f"s6{i}", 4, "tck06.done", data={"tag": i}))
        serial.append(close(f"t6{i}", f"s6{i}"))
    out.append(("serial-scopes", "06", "concurrent", dump(serial), "after the first close"))

    # Kind spoofing: a business event recorded as kind=spawn must not bypass src/kind checks.
    for case, variant in (("03", "nested"), ("05", "values"), ("08", "bounded")):
        spoof = []
        for rec in g(case, variant):
            if rec.get("kind") == "emit":
                rec = {k: v for k, v in rec.items() if k != "src"}
                rec["kind"] = "spawn"
            spoof.append(rec)
        out.append((f"emit-spoofed-as-spawn-{case}", case, variant, dump(spoof), "kind"))

    # TCK-07 lineage and pending.
    wrong_parent = [dict(r) for r in g("07", "finished")]
    for rec in wrong_parent:
        if rec.get("name") == "tck07.work.done":
            rec["parent_id"] = "bogus"
    out.append(("wrong-parent", "07", "finished", dump(wrong_parent), "parent_id"))
    pending_true = [dict(r) for r in g("07", "pending")]
    pending_true[-1] = close("t7", "s7", complete=True, pending=1)
    out.append(("pending-claims-complete", "07", "pending", dump(pending_true), "close.complete=True"))

    # TCK-08 samples.
    g8 = g("08", "bounded")
    str_sample = [dict(r) for r in g8]
    str_sample[2] = event("e81", "t8", "s8", 2, "tck08.frame", data={"delta": "1"})
    out.append(("string-sample", "08", "bounded", dump(str_sample), "not a JSON number"))

    # TCK-09 degraded honesty.
    no_degraded = [dict(r) for r in g("09", "dependent")]
    no_degraded[0] = meta()
    out.append(("degraded-dropped", "09", "dependent", dump(no_degraded), "meta.degraded"))

    # TCK-03 source hygiene.
    abs_src = [dict(r) for r in g("03", "nested")]
    abs_src[2] = {**abs_src[2], "src": {"file": "/tmp/x.py", "line": 1, "func": "f"}}
    out.append(("src-absolute", "03", "nested", dump(abs_src), "absolute"))
    dotdot = [dict(r) for r in g("03", "nested")]
    dotdot[2] = {**dotdot[2], "src": {"file": "conformance/emitter/../x.py", "line": 1, "func": "f"}}
    out.append(("src-dotdot", "03", "nested", dump(dotdot), ".."))
    missing_file = [dict(r) for r in g("03", "nested")]
    missing_file[2] = {**missing_file[2], "src": {"file": "conformance/emitter/drivers/nope.py", "line": 1, "func": "f"}}
    out.append(("src-file-missing", "03", "nested", dump(missing_file), "does not exist"))
    noise = [dict(r) for r in g("03", "nested")]
    noise[4] = {**noise[4], "src": {"file": SRC_FILE, "line": 1, "func": "Tck03Async.MoveNext"}}
    out.append(("src-func-noise", "03", "nested", dump(noise), "state-machine noise"))
    no_src = [dict(r) for r in g("03", "nested")]
    no_src[2] = {k: v for k, v in no_src[2].items() if k != "src"}
    out.append(("src-missing-strict-exit3", "03", "nested", dump(no_src), "no src.file"))

    return out


def run_controls(harness: Harness) -> None:
    """Prove nearby wrong outcomes are distinct and rejected by the harness."""
    h = harness
    # 04: only meta -> SCOPE_ABSENT, scopes 0.
    only_meta = dump([meta()])
    code, doc, _ = h.cli("04", only_meta)
    assert code == 2 and doc["evidence"][0]["scopes"] == 0, "scope-absent control"
    codes = {d["code"] for d in doc["evidence"][0]["rules"][0].get("diagnostics", [])}
    assert "SCOPE_ABSENT" in codes, codes
    expect_fail(h, "scope-absent", "04", "sentinel", only_meta, "found 0 scopes")

    # 04: condition unmet -> CONDITION_UNMET, not_matched.
    unmet = dump(
        [
            meta(),
            event("s4", "t4", "s4", 1, "tck04.scope", kind="scope", src=False),
            close("t4", "s4"),
        ]
    )
    code, doc, _ = h.cli("04", unmet)
    assert code == 2, "condition-unmet exit"
    rule = doc["evidence"][0]["rules"][0]
    assert rule["status"] == "INSUF" and rule["scopes"][0]["state"] == "not_matched", "condition-unmet state"
    codes = {d["code"] for d in rule.get("diagnostics", [])}
    assert "CONDITION_UNMET" in codes, codes
    expect_fail(h, "condition-unmet", "04", "sentinel", unmet, "events")

    # 04: no close -> missing_closure non-empty, same exit 2 and CLOSURE_UNRELIABLE.
    no_close = dump(golden("04", "sentinel")[:-1])
    code, doc, _ = h.cli("04", no_close)
    assert code == 2 and len(doc["evidence"][0]["missing_closure"]) == 1, "no-close control"
    codes = {d["code"] for d in doc["evidence"][0]["rules"][0].get("diagnostics", [])}
    assert "CLOSURE_UNRELIABLE" in codes, codes
    expect_fail(h, "no-close", "04", "sentinel", no_close, "missing close record")

    # 03/04: empty src -> strict hygiene exit 3 with no JSON verdict.
    no_src = [dict(r) for r in golden("04", "sentinel")]
    no_src[2] = {k: v for k, v in no_src[2].items() if k != "src"}
    code, doc, stderr = h.cli("04", dump(no_src))
    assert code == 3 and doc is None, "empty-src control"
    assert "src.file" in stderr, stderr
    expect_fail(h, "empty-src", "04", "sentinel", dump(no_src), "tract check exit 3")

    # 07: wrong parent -> FAIL/LINEAGE_BROKEN.
    wrong = [dict(r) for r in golden("07", "finished")]
    for rec in wrong:
        if rec.get("name") == "tck07.work.done":
            rec["parent_id"] = "bogus"
    code, doc, _ = h.cli("07", dump(wrong))
    assert code == 1, "wrong-parent exit"
    codes = {d["code"] for d in doc["evidence"][0]["rules"][0].get("diagnostics", [])}
    assert "LINEAGE_BROKEN" in codes, codes
    expect_fail(h, "wrong-parent", "07", "finished", dump(wrong), "parent_id")

    # 08: string sample is also EXPR_UNEVALUABLE but the harness rejects the type.
    g8 = golden("08", "bounded")
    string_sample = [dict(r) for r in g8]
    string_sample[2] = event("e81", "t8", "s8", 2, "tck08.frame", data={"delta": "1"})
    code, doc, _ = h.cli("08", dump(string_sample))
    assert code == 2, "string-sample exit"
    codes = {d["code"] for d in doc["evidence"][0]["rules"][0].get("diagnostics", [])}
    assert "EXPR_UNEVALUABLE" in codes, codes
    expect_fail(h, "string-sample", "08", "bounded", dump(string_sample), "not a JSON number")

    # 03 root-outside accepts both fail-closed shapes, and rejects a fabricated path.
    shape_a = dump([meta()])
    h.verify("03", "root-outside", shape_a)
    shape_b = dump(
        [
            meta(),
            event("s3", "t3", "s3", 1, "tck03.scope", kind="scope", src=False),
            close("t3", "s3", complete=False, err={"type": "SourceRootError", "message": "outside root"}),
        ]
    )
    h.verify("03", "root-outside", shape_b)
    fabricated = dump(golden("03", "nested"))
    try:
        h.verify("03", "root-outside", fabricated)
    except ve.VerifyError:
        pass
    else:
        raise AssertionError("root-outside accepted a recorded src.file")

    # 02: the first process must already have written a complete A session.
    step_spec = h.expectations["02"]["variants"]["pair"]["driver"][0]["evidence_check"]
    a_session = dump(
        [
            meta(),
            event("s2", "t2", "s2", 1, "tck02.scope", kind="scope", src=False),
            event("e2", "t2", "s2", 2, "tck02.marker", data={"which": "A"}),
            close("t2", "s2"),
        ]
    )
    h.verify_spec("02", step_spec, a_session)
    expect_spec_fail(h, "02-first-round-meta-only", "02", step_spec, dump([meta()]), "found 0 scopes")
    expect_spec_fail(h, "02-first-round-b-marker", "02", step_spec, dump(golden("02", "pair")), "want 'A'")


def run(tract_bin: str, verbose: bool = False) -> list[str]:
    """Run the selftest; return a list of failure messages (empty on success)."""
    failures: list[str] = []
    with tempfile.TemporaryDirectory(prefix="tract-emitter-selftest-") as tmp:
        harness = Harness(tract_bin, Path(tmp))
        for case, variant in GOLDEN_CASES:
            try:
                harness.verify(case, variant, dump(golden(case, variant)))
                if verbose:
                    print(f"  ok   golden {case}/{variant}")
            except Exception as exc:  # noqa: BLE001 - report and keep going
                failures.append(f"golden {case}/{variant}: {exc}")
        for name, case, variant, payload, needle in mutation_cases(harness):
            try:
                expect_fail(harness, name, case, variant, payload, needle)
                if verbose:
                    print(f"  ok   mutation {name} rejected")
            except Exception as exc:  # noqa: BLE001
                failures.append(f"mutation {name}: {exc}")
        try:
            run_controls(harness)
            if verbose:
                print("  ok   controls")
        except Exception as exc:  # noqa: BLE001
            failures.append(f"controls: {exc}")
    return failures


def main() -> int:
    print("run through run.py --selftest", file=sys.stderr)
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
