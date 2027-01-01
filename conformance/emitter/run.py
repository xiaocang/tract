#!/usr/bin/env python3
"""Black-box runner for the Tract Emitter TCK.

Usage:
  run.py --selftest [--tract-bin PATH] [--verbose]
  run.py [--driver NAME ...] [--case NN ...] [--variant NAME ...] [--include-09]
         [--tract-bin PATH] [--list]

Each language driver is `drivers/<language>/run.sh` and is invoked as
`run.sh <case> <variant>` with the environment described in README.md.
The runner calls the real `tract check` binary and the shared verifier.

Standard library only.
"""

from __future__ import annotations

import argparse
import atexit
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

TCK_ROOT = Path(__file__).resolve().parent
REPO_ROOT = TCK_ROOT.parent.parent
sys.path.insert(0, str(TCK_ROOT))

import verify_evidence as ve  # noqa: E402

CASE_IDS = ["01", "02", "03", "04", "05", "06", "07", "08", "09"]
REQUIRED_CASES = CASE_IDS[:8]
DRIVER_TIMEOUT = 300


def load_expectations(case: str) -> dict:
    return json.loads((TCK_ROOT / "expectations" / f"{case}.json").read_text("utf-8"))


def build_tract_bin() -> str:
    out = tempfile.mkdtemp(prefix="tract-emitter-bin-")
    atexit.register(shutil.rmtree, out, True)
    binary = Path(out) / "tract"
    proc = subprocess.run(
        ["go", "build", "-o", str(binary), "./cmd/tract"],
        cwd=str(REPO_ROOT),
        capture_output=True,
        text=True,
    )
    if proc.returncode != 0:
        raise SystemExit(f"go build failed:\n{proc.stderr}")
    return str(binary)


def resolve_binary_path(candidate: str) -> str:
    # Bare command names keep PATH lookup; anything with a separator is a
    # filesystem path and must survive the verifier's temporary cwd.
    if os.sep in candidate or (os.altsep and os.altsep in candidate):
        return str(Path(candidate).expanduser().resolve())
    return candidate


def resolve_tract_bin(args) -> str:
    if args.tract_bin:
        return resolve_binary_path(args.tract_bin)
    env_bin = os.environ.get("TRACT_BIN")
    if env_bin:
        return resolve_binary_path(env_bin)
    return build_tract_bin()


def discover_drivers() -> dict[str, Path]:
    drivers: dict[str, Path] = {}
    root = TCK_ROOT / "drivers"
    if not root.is_dir():
        return drivers
    for entry in sorted(root.iterdir()):
        if entry.is_dir() and (entry / "run.sh").is_file():
            drivers[entry.name] = entry / "run.sh"
    return drivers


def check_step_output(step: dict, rc: int, stdout: str, stderr: str, label: str) -> None:
    want = step.get("exit", "zero")
    if want == "zero" and rc != 0:
        raise ve.VerifyError(f"{label}: driver exit {rc}, want 0; stderr: {stderr.strip()[:300]}")
    if want == "nonzero" and rc == 0:
        raise ve.VerifyError(f"{label}: driver exit 0, want nonzero")
    if isinstance(want, int) and rc != want:
        raise ve.VerifyError(f"{label}: driver exit {rc}, want {want}")
    for needle in step.get("stdout_contains", []):
        if needle not in stdout:
            raise ve.VerifyError(f"{label}: stdout missing {needle!r}")
    for needle in step.get("stderr_contains", []):
        if needle not in stderr:
            raise ve.VerifyError(f"{label}: stderr missing {needle!r}")
    for needle in step.get("stderr_not_contains", []):
        if needle in stderr:
            raise ve.VerifyError(f"{label}: stderr contains forbidden {needle!r}")


def read_meta_run_id(path: Path) -> str | None:
    if not path.exists():
        return None
    first = path.read_text("utf-8").split("\n", 1)[0]
    if not first:
        return None
    try:
        record = json.loads(first)
    except json.JSONDecodeError:
        return None
    if record.get("type") != "meta":
        return None
    value = record.get("run_id")
    return value if isinstance(value, str) else None


def run_variant(driver: Path, driver_name: str, case: str, variant: str, exp: dict, tract_bin: str) -> None:
    spec = exp["variants"][variant]
    env_spec = spec.get("env", {})
    contract = TCK_ROOT / exp["contract"]
    work = Path(tempfile.mkdtemp(prefix=f"tract-tck-{driver_name}-{case}-{variant}-"))
    try:
        cwd_dir = work / "cwd"
        cwd_dir.mkdir()
        evidence_dir = work / "evidence"
        evidence_dir.mkdir()
        evidence = evidence_dir / "evidence.jsonl"
        other_root = work / "other-root"
        other_root.mkdir()
        env = os.environ.copy()
        for key in ("TRACT_EVIDENCE", "TRACT_SOURCE_ROOT", "TRACT_SRC_ROOT"):
            env.pop(key, None)
        env["TRACT_TCK_ROOT"] = str(TCK_ROOT)
        evidence_mode = env_spec.get("evidence", "path")
        if evidence_mode == "path":
            env["TRACT_EVIDENCE"] = str(evidence)
        elif evidence_mode == "empty":
            env["TRACT_EVIDENCE"] = ""
        elif evidence_mode != "unset":
            raise ve.VerifyError(f"unknown evidence env mode {evidence_mode!r}")
        source_root_mode = env_spec.get("source_root", "repo")
        source_root = REPO_ROOT
        if source_root_mode == "repo":
            env["TRACT_SOURCE_ROOT"] = str(REPO_ROOT)
        elif source_root_mode == "other":
            env["TRACT_SOURCE_ROOT"] = str(other_root)
            source_root = other_root
        elif source_root_mode != "unset":
            raise ve.VerifyError(f"unknown source_root env mode {source_root_mode!r}")
        cwd_mode = env_spec.get("cwd", "temp")
        if cwd_mode == "temp":
            cwd = cwd_dir
        elif cwd_mode == "repo-subdir":
            cwd = TCK_ROOT
        else:
            raise ve.VerifyError(f"unknown cwd mode {cwd_mode!r}")

        steps = spec.get("driver") or [{"args": [variant], "exit": "zero"}]
        run_ids: list[str | None] = []
        for index, step in enumerate(steps, start=1):
            label = f"{driver_name} {case}/{variant} step {index}"
            proc = subprocess.run(
                [str(driver), case, *step.get("args", [variant])],
                cwd=str(cwd),
                env=env,
                capture_output=True,
                text=True,
                timeout=DRIVER_TIMEOUT,
            )
            check_step_output(step, proc.returncode, proc.stdout, proc.stderr, label)
            if spec.get("run_id_must_change"):
                run_ids.append(read_meta_run_id(evidence))

        if spec.get("cwd_empty") and cwd_mode == "temp":
            leftovers = sorted(p.name for p in cwd.iterdir())
            if leftovers:
                raise ve.VerifyError(f"cwd was not empty after the driver: {leftovers}")

        forbidden = None
        if spec.get("mode") == "root-outside":
            forbidden = [str(REPO_ROOT), str(other_root)]
        ve.verify_variant(
            case,
            variant,
            evidence,
            exp,
            tract_bin,
            contract,
            REPO_ROOT,
            work,
            extra_forbidden=forbidden,
        )
        if spec.get("run_id_must_change"):
            if any(run_id is None for run_id in run_ids):
                raise ve.VerifyError("could not read meta.run_id after a driver step")
            if len(run_ids) < 2 or run_ids[0] == run_ids[-1]:
                raise ve.VerifyError(f"session run_id did not change across processes: {run_ids}")
    finally:
        shutil.rmtree(work, ignore_errors=True)


def selftest(tract_bin: str, verbose: bool) -> int:
    sys.path.insert(0, str(TCK_ROOT / "selftest"))
    import selftest as selftest_module  # noqa: PLC0415

    failures = selftest_module.run(tract_bin, verbose=verbose)
    if failures:
        for message in failures:
            print(f"FAIL {message}")
        print(f"selftest: {len(failures)} failure(s)")
        return 1
    print("selftest: all golden sessions accepted, all mutations rejected")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Tract Emitter TCK runner")
    parser.add_argument("--tract-bin", help="path to a prebuilt tract binary")
    parser.add_argument("--selftest", action="store_true", help="run the harness selftest")
    parser.add_argument("--driver", action="append", help="driver name (directory under drivers/)")
    parser.add_argument("--case", action="append", help="case id, e.g. 03")
    parser.add_argument("--variant", action="append", help="variant name filter")
    parser.add_argument("--include-09", action="store_true", help="also run the dynamic-adapter case 09")
    parser.add_argument("--list", action="store_true", help="list cases and variants")
    parser.add_argument("--verbose", action="store_true")
    args = parser.parse_args(argv)

    if args.list:
        for case in CASE_IDS:
            exp = load_expectations(case)
            variants = ", ".join(sorted(exp["variants"]))
            print(f"{case} {exp['title']}: {variants}")
        return 0

    tract_bin = resolve_tract_bin(args)
    if args.selftest:
        return selftest(tract_bin, args.verbose)

    drivers = discover_drivers()
    if args.driver:
        missing = [name for name in args.driver if name not in drivers]
        if missing:
            print(f"no driver entry point drivers/<name>/run.sh for: {', '.join(missing)}", file=sys.stderr)
            return 2
        selected = {name: drivers[name] for name in args.driver}
    else:
        selected = drivers
    if not selected:
        print("no drivers found under conformance/emitter/drivers/", file=sys.stderr)
        return 2

    if args.case:
        cases = args.case
    elif args.include_09:
        cases = CASE_IDS
    else:
        cases = REQUIRED_CASES
    passed = 0
    failed = 0
    for driver_name, driver in selected.items():
        for case in cases:
            exp = load_expectations(case)
            if exp.get("dynamic_only") and not args.include_09:
                continue
            variants = sorted(exp["variants"])
            if args.variant:
                variants = [v for v in variants if v in args.variant]
            for variant in variants:
                try:
                    run_variant(driver, driver_name, case, variant, exp, tract_bin)
                    passed += 1
                    print(f"PASS {driver_name} {case}/{variant}")
                except Exception as exc:  # noqa: BLE001 - report every variant
                    failed += 1
                    print(f"FAIL {driver_name} {case}/{variant}: {exc}")
    print(f"{passed} passed, {failed} failed")
    return 1 if failed else 0


if __name__ == "__main__":
    raise SystemExit(main())
