# Emitter TCK

Black-box conformance tests for a minimal Tract evidence emitter. The behavior
under test is specified in [RFC 0003](../../docs/emitter-spec.md); this
directory holds the fixtures, the per-language driver contract, the shared
standard-library verifier and a selftest that proves the harness rejects bad
evidence.

The TCK never imports the emitter. A language driver calls the emitter with a
fixed scenario, and the shared verifier reads the raw JSONL and the output of
the real `tract check --format json --src-hygiene strict` binary.

## Layout

```text
conformance/emitter/
  README.md                     this file
  cases/01-shortcircuit/        contract.tract.yaml for each case
  cases/02-session/
  ...
  cases/09-degraded/
  expectations/01.json          expected driver calls, evidence shape and check results
  expectations/...
  expectations/09.json
  verify_evidence.py            strict JSONL decoder + wire checks + check-report assertions
  run.py                        runner: builds tract, invokes drivers, runs selftest
  selftest/selftest.py          synthetic golden sessions and mutations
  drivers/<language>/run.sh     added by each language change (see below)
```

## Running

```sh
# Harness selftest (synthetic evidence, no language driver needed)
python3 conformance/emitter/run.py --selftest

# One language, all required cases 01-08
python3 conformance/emitter/run.py --driver python

# One case or one variant
python3 conformance/emitter/run.py --driver python --case 03
python3 conformance/emitter/run.py --driver python --case 03 --variant git-root

# Windows: run drivers through Git Bash explicitly
python3 conformance/emitter/run.py --driver python --bash "C:\Program Files\Git\bin\bash.exe"

# List cases and variants
python3 conformance/emitter/run.py --list
```

`run.py` builds `./cmd/tract` once with `go build` when `--tract-bin` is not
given and `TRACT_BIN` is unset. It runs every variant in its own temporary
directory and prints one line per variant (`PASS` or `FAIL`) plus a summary.
Any failed variant makes the process exit non-zero, and so does a filter that
selects no variant at all (for example a mistyped `--variant`).

On Windows native Python cannot execute `run.sh` directly. The runner invokes
drivers as `<bash> <driver>/run.sh <case> <variant>`: it uses `--bash` when
given, else `TCK_BASH`, else Git for Windows' `bash.exe` under
`%ProgramFiles%\Git`, `%ProgramFiles(x86)%\Git` or `%LOCALAPPDATA%\Programs\Git`,
and only then any `bash` on `PATH`. A built `tract` binary is named `tract.exe`.

## Driver contract (v1)

Each language adds `conformance/emitter/drivers/<language>/run.sh` (executable;
`<language>` is `go`, `python`, `typescript`, `csharp` or `lua`) and its source
files in the same directory. The runner discovers `drivers/*/run.sh`; there is
no registry to update.

**Invocation.** The runner calls:

```sh
drivers/<language>/run.sh <case> <variant>
```

On Windows the same script runs through bash: `bash drivers/<language>/run.sh <case> <variant>`.

- `<case>` is a two-digit id, `01` through `09`.
- `<variant>` is the variant id from `expectations/<case>.json`, except for
  TCK-02: the variant is `pair`, and the runner invokes the driver twice with
  `first` and `second` (the `driver` list in `expectations/02.json`).

**Environment set by the runner.**

| Variable | Meaning |
| --- | --- |
| `TRACT_EVIDENCE` | Absolute path of this session's evidence file. Not set for TCK-01 `unset` and `business-error`; the empty string for TCK-01 `empty-env`. TCK-02 `first` and `second` receive the same path. |
| `TRACT_SOURCE_ROOT` | Absolute path of the tract checkout root. Unset for TCK-03 `git-root` and `git-root-outside-cwd` (the emitter must find the root by walking up to `.git` from the source file). For TCK-03 `root-outside` it points to an empty directory that contains no source file. |
| `TRACT_TCK_ROOT` | Absolute path of `conformance/emitter`. |

The legacy `TRACT_SRC_ROOT` variable is removed from the environment. The
runner also clears any inherited `TRACT_EVIDENCE` and `TRACT_SOURCE_ROOT`.

**Working directory.** A fresh empty temporary directory outside the checkout,
except for TCK-03 `git-root`, where it is `conformance/emitter` (a checkout
subdirectory, not the root); TCK-03 `git-root-outside-cwd` uses the temporary
directory outside the checkout with `TRACT_SOURCE_ROOT` unset. Drivers must not write into the working
directory; build artifacts belong in the driver directory or a system
temporary directory. TCK-01 asserts the working directory is still empty.

**Exit status and output.**

- Exit `0` means the driver's own assertions passed.
- TCK-04 is the exception: the sentinel exception must escape uncaught, so the
  process exits non-zero and stderr contains `TCK04-SENTINEL-7f3a9c`. If the
  driver finds that the exception object was replaced, it must print
  `TCK04-SENTINEL-REPLACED` and exit 3 instead.
- TCK-01 drivers print `TCK01-CALLBACK-OK` from inside the business callback.
  For `business-error` the driver verifies that the original exception object
  escapes the emitter's scope call (identity where the language has it), then
  exits 0; a swallowed or replaced exception makes it exit non-zero.
- Anything else the driver prints is diagnostic only; keep it short.

**What the driver checks itself.** Language-specific facts the shared
verifier cannot know:

- TCK-03: `src.file` equals the driver's own checkout-relative source path
  (`conformance/emitter/drivers/<language>/...`), and `src.func` names the
  expected user functions (for example `Tck03Async` rather than
  `MoveNext`/`d__`). The shared verifier additionally requires the file to
  exist under the checkout root, the path to be portable, and `src.func` to
  contain no state-machine noise.
- TCK-04: the sentinel exception object is the same object that was raised
  (identity where the language has it, or the same value otherwise), and the
  driver re-raises it unchanged.
- TCK-06: four workers use a real barrier so all four scopes are open before
  any closes; closes are staggered. Every scope must also have emitted its
  first business event (`tck06.tag`) before the earliest close record, so the
  scopes overlap instead of running one after another.
- TCK-07 `pending`: the blocked worker is released only after the scope call
  returns (the close record has been written), then joined and cleaned up.
- TCK-01: a payload that cannot be serialized is passed while recording is
  disabled and must not raise; the business callback runs. For
  `business-error`, the original exception object escapes the emitter's scope
  call and the driver exits 0 only after confirming that identity.

## Cases and variants

Every case uses a fixed scope and fixed event names. The contract is in
`cases/<case>/contract.tract.yaml`; the exact expected check results, rule
statuses and diagnostic codes are in `expectations/<case>.json`.

| Case | Scope | Variants | What it proves |
| --- | --- | --- | --- |
| 01 short-circuit | `tck01.scope` | `unset`, `empty-env`, `business-error` | No file, no serialization, no emitter exception when `TRACT_EVIDENCE` is unset or empty; business callback still runs; business exception propagates. |
| 02 session | `tck02.scope` | `pair` (`first`, `second`) | First process writes a complete A session (checked before the second runs); the second process truncates it: one `meta`, only session B, UTF-8 without BOM, LF only, trailing LF, new `run_id`. |
| 03 source | `tck03.scope` | `nested`, `git-root`, `git-root-outside-cwd`, `root-outside` | Real checkout-relative source file and clean function names from a non-root cwd and via `.git` discovery, including a cwd outside the checkout; out-of-root source fails closed without leaking a path. |
| 04 exception | `tck04.scope` | `sentinel` | Original exception escapes; `close.complete=false`, `pending_async=0`, minimal `close.err`; check `2/INSUF/CLOSURE_UNRELIABLE`, `missing_closure=[]`. |
| 05 values | `tck05.scope` | `values`, `missing`, `coerced`, `unsupported` | Explicit null vs missing vs falsey vs `42`/`"42"` and nested values; missing gives `2/FIELD_MISSING`; coercion gives `1/ASSERT_FALSE`; unrepresentable payload is rejected without crashing the caller and closes incomplete. |
| 06 concurrent | `tck06.scope` (x4) | `concurrent` | Four interleaved scopes keep separate ids, seq and events; all four roots and all four `tck06.tag` events precede the first close; every scope is evaluated. |
| 07 async | `tck07.scope` | `finished`, `pending` | Completed spawn passes `async_from`; an unfinished spawn closes with `pending_async=1` and yields `2/INSUF/CLOSURE_UNRELIABLE`; a late event is not recorded. |
| 08 samples | `tck08.scope` | `bounded`, `over-positive`, `over-negative`, `zero-sample` | Raw numeric deltas; bounded passes, both overruns fail with `ASSERT_FALSE`; a reliably closed scope with zero samples is `2/INSUF/EXPR_UNEVALUABLE`. |
| 09 degraded | `tck09.scope` | `dependent`, `observed-violation`, `unrelated` | `meta.degraded` downgrades dependent rules to `INSUF`, leaves an observed forbidden event `FAIL` (exit 1), and leaves unrelated healthy rules `PASS`. Dynamic adapters only. |

### Event and field reference

| Case | Events (in order) and data |
| --- | --- |
| 01 | `tck01.done` (data may contain an unserializable value for `unset`/`empty-env`). |
| 02 | `tck02.marker` `{"which":"A"}` for `first`, `{"which":"B"}` for `second`. |
| 03 | `tck03.start` `{"step":1}`; `tck03.nested` `{"step":2}` from a named nested function; `tck03.async_done` `{"step":3}` from a named async function after awaiting; `tck03.done` `{"ok":true}`. |
| 04 | `tck04.before` `{"phase":"before"}`, then raise the sentinel (`TCK04-SENTINEL-TCK04-SENTINEL-7f3a9c`, optionally followed by a newline and long text). |
| 05 | `tck05.values`: `values` `{"null_field":null,"zero":0,"false_field":false,"empty":"","num":42,"num_str":"42","nested":{"a":1,"b":[true,null,"x"]},"extra":"kept"}`; `missing` drops `null_field`; `coerced` sets `"num":"42"`; `unsupported` emits a payload containing `NaN` (rejected), then `tck05.after` `{"continued":true}`. |
| 06 | Per worker i = 1..4: `tck06.tag` `{"tag":i}`, `tck06.mid` `{"tag":i}`, `tck06.done` `{"tag":i}`. |
| 07 | Spawn name `tck07.spawn`; target `tck07.work.done` `{"n":1}` with `parent_id` = spawn id. `pending` spawns twice: first finishes, second stays blocked until after close. |
| 08 | `tck08.frame` `{"delta":<number>}`: `bounded` 1,-2,0,2; `over-positive` 3,1; `over-negative` -3,1; `zero-sample` none. |
| 09 | `tck09.start` `{"phase":"start"}`, `tck09.hook` `{"mounted":true}`, `tck09.unrelated` `{"ok":true}`, `tck09.forbidden` `{"bad":true}`; `meta.degraded` lists `tck09.hook`, `tck09.forbidden` or `tck09.other`. |

## Verifier and selftest

`verify_evidence.py` decodes every line with duplicate-key and
`NaN`/`Infinity` rejection, checks record types and required fields, unique
event ids, per-scope strictly increasing `seq`, one close per scope, no event
after its close, and trace consistency. It applies the expectations, runs the
real CLI, and checks the exit code, `evidence[].scopes`, `missing_closure`,
each rule's status and diagnostic codes, and each selected scope's state.
Python's `False == 0` is never used: every value comparison checks the JSON
type first.

`selftest/selftest.py` builds a synthetic golden session for every case and
variant, verifies it through the same path, and then mutates one property at a
time (BOM, CRLF, duplicate key, `NaN`, two metas, missing/extra close, missing
`close.err`, extra `close.err` keys, multiline or over-long message, `false`
for `0`, coerced `"42"`, tag leak, missing scope, serial non-interleaved
scopes, business events recorded as `kind=spawn`, wrong parent, pending
claimed complete, string sample, dropped `degraded`, absolute/`..`/missing
`src`, state-machine `src.func`, missing `src`). Every mutation must be
rejected. It also checks the nearby CLI outcomes the harness relies on:
`SCOPE_ABSENT` (exit 2, 0 scopes), `CONDITION_UNMET` (exit 2, `not_matched`),
missing close (exit 2, non-empty `missing_closure`, `CLOSURE_UNRELIABLE`),
empty `src` (exit 3, no JSON), wrong parent (exit 1, `LINEAGE_BROKEN`) and a
string sample (exit 2, `EXPR_UNEVALUABLE`). TCK-03 `root-outside` accepts both
fail-closed shapes: only `meta` (`SCOPE_ABSENT`) or an incomplete close with
`close.err` (`CLOSURE_UNRELIABLE`/`EXPR_UNEVALUABLE`); a recorded or fabricated
path is rejected.

## Scope and limits

- Required for every explicit in-process emitter: TCK-01 through TCK-08.
- TCK-09 is required only for dynamic or non-invasive adapters. P0 ships its
  fixtures and synthetic selftest coverage; the five explicit reference
  emitters do not implement it for 0.1.
- A passing run covers the fixed scenarios on the tested language, runtime and
  mode. It does not prove behavior for every application stack, external
  systems, uninstrumented code, cross-process capture, global performance, or
  absence of sensitive data.
- `--src-hygiene strict` checks protocol hygiene only. The TCK driver and
  verifier add the checkout-relative existence and function-name checks.
