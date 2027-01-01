# RFC 0003 — Minimal Emitter 0.1

**Status:** Draft. Normative for emitters that claim conformance with the
[Emitter TCK](../conformance/emitter/README.md).

This document defines the behavior a minimal evidence emitter must expose. It
does not change the checker, the contract language, the CLI, or the wire
format: an emitter is a producer of `tract-evidence/0.1`
([RFC 0002](evidence-protocol.md)), and the checker stays the only authority
for verdicts. The Emitter TCK exercises the requirements below through the
real `tract check` binary and the raw JSONL a driver writes.

The host language API is free: names, types and idioms follow the language.
The wire output is not free. Every requirement marked MUST is observable by a
black-box driver that calls the emitter, runs its own scenario, and lets the
shared verifier inspect the evidence.

## 1. Scope and wire pin

An emitter is a single-file or single-module, standard-library-only producer.
It is not a test framework, not a verdict engine, and not a platform SDK.

- The wire format is `tract-evidence/0.1` exactly as defined by RFC 0002.
- One process writes at most one session to one `TRACT_EVIDENCE` file. The
  file is truncated once per process. Sharing one path between concurrent
  processes and cross-process lineage are out of scope for 0.1.
- Language differences belong in the emitter's API and in `event.src`. A
  runtime or test-runner dialect is not part of this specification.

## 2. Required capabilities

### 2.1 Scope lifecycle

- A scope records a root event with `kind: "scope"`, `id` equal to its
  `scope_id`, and `seq` 1. `seq` is a signed integer that strictly increases
  within one scope. It is per scope, not a global counter.
- Every scope writes exactly one `close` record on normal exit and on
  exceptional exit. A missing `close` is never a valid outcome.
- `close.complete` is `true` only when the scope body returned normally, no
  event payload in the scope was rejected, and `pending_async` is zero.
  `close.pending_async` reports the actual number of outstanding launches at
  close time.
- After `close`, the scope accepts no more events: an event or `finish` after
  close must not modify the evidence. `finish` is idempotent.

### 2.2 Raw boundary facts

- `emit(name, data)` records a `kind: "emit"` event whose `data` is the
  caller's JSON object. Field names, nesting and JSON types are preserved
  exactly (see §5).
- One observation is one record: all fields of the same observation go into a
  single event's `data`.
- The emitter records facts only. It MUST NOT compute verdicts, evaluate
  contract assertions, filter fields through a hard-coded whitelist, or hash
  values by default.

### 2.3 Async lineage and concurrency isolation

- `spawn(name)` records a `kind: "spawn"` event and returns a handle. Events
  recorded through the handle carry `parent_id` equal to the launch event's
  `id`. `finish()` releases the outstanding slot.
- Concurrent scopes in one process keep independent `scope_id`, independent
  per-scope state and independent `seq` counters. Events never leak from one
  scope into another, and closing one scope never closes or corrupts another.
- A scope that leaves a launch unfinished records `complete: false` with the
  outstanding `pending_async`. The checker then reports `INSUF`
  (`CLOSURE_UNRELIABLE`) instead of proving absence.

### 2.4 Source location

- Every `emit` records `src.file` (repository-relative POSIX path) and
  `src.func` (the user-visible function name); `src.line` is the call site
  line when available. A compiler-generated async state machine is reported
  under the original function name, not `MoveNext` or `d__N`.
- `src.file` MUST name a file that exists under the checkout root
  (TCK-03). Root resolution is, in order:
  1. `TRACT_SOURCE_ROOT`, when set. It is authoritative: a source file outside
     it fails closed rather than falling back to `.git` discovery.
  2. Otherwise, walk upward from the emitting source file's directory looking
     for `.git`.
  3. If no root contains the source file, fail closed.
- Fail closed means the affected record is rejected rather than written with a
  guess: never write an absolute path, a path containing `..` or a backslash,
  or a fabricated relative path. An emit whose source cannot be resolved is
  not written and its scope closes `complete: false` with `close.err`. A scope
  whose entry source cannot be resolved is not recorded; the session may then
  contain only `meta`. The emitter does not raise into the caller, and the
  check cannot pass on the rejected record (exit 2: `SCOPE_ABSENT` when the
  scope is absent, or `INSUF` when the scope is incomplete).
- `--src-hygiene strict` remains a protocol gate on the evidence file: a
  synthetic record with a missing `src` still exits 3. That is not the
  emitter's fail-closed response and the TCK covers it as a negative control.
- Source reporting is independent of the process working directory: a driver
  started from a checkout subdirectory or from an unrelated directory still
  reports the checkout-relative path.
- `--src-hygiene strict` checks protocol hygiene only (presence and
  portability). It does not prove that the file exists, that the function is
  the real caller, or that a language-specific state-machine name is absent;
  the TCK driver checks those separately.

### 2.5 Degraded instrumentation (dynamic adapters only)

- A dynamic or non-invasive adapter that cannot attach a hook records the
  affected event names in `meta.degraded` and never claims healthy capture for
  them.
- TCK-09 is required only for dynamic/non-invasive adapters. The explicit
  in-process reference emitters are not required to implement degradation
  reporting for 0.1.

## 3. Disabled environment

When `TRACT_EVIDENCE` is unset or empty, every emitter API call is a no-op
that still executes the caller's code (TCK-01):

- No file is created or opened.
- No evidence JSON is encoded and no call stack is captured. A payload that
  could not be serialized is accepted in this state because it is never
  serialized.
- The emitter raises no exception of its own.
- The caller's own exceptions propagate unchanged.

This specification does not claim zero CPU or zero allocations; it requires no
side effects, no serialization, no stack capture, and no emitter-originated
exceptions. The cost of evaluating business arguments is not emitter cost.

## 4. Session framing and encoding

- On first use with `TRACT_EVIDENCE` set, the process truncates the file once
  and writes exactly one `meta` record: `spec: "tract-evidence/0.1"`,
  `run_id` (unique per session), `sdk`, and an integer `ts`.
- The file is UTF-8 without BOM, LF line endings only, one JSON object per
  line, and ends with LF (TCK-02).
- A second process writing the same path truncates the first session; the file
  holds only the last session, with exactly one `meta` record.
- Event `id` values are unique across the session. Every event and close of a
  scope uses the same `trace_id`.
- Writes are linearized with state changes: a scope's `close` is written after
  the last event the scope accepts, and an event written after close is never
  recorded.

## 5. Values and errors

### 5.1 JSON values

The emitter preserves the JSON type of every field and distinguishes a
missing field from an explicit `null` and from falsey values: `0`, `false`,
`""`, and `42` versus `"42"`.

- Go, Python, TypeScript and C# use the language's native null semantics in
  its map/dict/object representation. No extra wrapper type is introduced.
- Lua cannot distinguish an absent key from `nil`, so it defines a module-level
  sentinel (`tract.NULL`) for an explicit JSON `null`.

### 5.2 Unrepresentable values

When a payload cannot be represented faithfully as JSON (for example a
TypeScript sparse array, `NaN` or `Infinity`, a cyclic reference, a function
value, or a non-string-keyed map), the emitter MUST NOT coerce or silently
drop the value. It rejects that record and marks the current scope
`complete: false` with `close.err`, and it does not crash the business flow:
no exception is raised into the caller. The malformed event is not written.
Later events in the same scope are still recorded, but the scope can never
be complete.

### 5.3 `close.err`

`close.err` is an emitter requirement introduced by this specification. The
checker ignores `close.err` and decides from `close.complete` (and
`pending_async`) alone; this document does not claim the checker depends on
it.

When a scope closes with `complete: false` because of an exception or a
rejected payload, the emitter writes `close.err` as a JSON object with the
minimal safe shape:

```json
{"type": "<type name>", "message": "<optional single-line summary>"}
```

- `type` is a non-empty short string naming the error type (for example an
  exception class name or a stable error kind), at most 128 characters.
- `message` is optional. When present it is a single line (no CR or LF) and
  truncated to at most 200 characters.
- No other keys. No stack trace, no reflection or expansion of arbitrary
  object properties, no nested structures. This is emitter debugging
  information only.

### 5.4 Exceptions

When the caller's code throws inside a scope, the emitter closes the scope
with `complete: false`, the actual `pending_async`, and `close.err`, and then
lets the original exception object propagate unchanged: same object identity
where the language has identity, never wrapped, never swallowed. The checker
decides `INSUF` from `complete: false`.

### 5.5 Facts and privacy

- Event `err` is caller data, not the emitter's error channel.
- The emitter does not redact `data`; callers pass only the fields a contract
  needs and protect sensitive values explicitly (for example by hashing at
  the call site).
- Do not write JSONL through a test-runner log (such as TRX) or an external
  conversion script by default. An explicit user-built importer is outside
  this specification.

## 6. TCK and conformance boundary

The TCK lives in [`conformance/emitter/`](../conformance/emitter/README.md).
It is black-box: a per-language driver runs fixed scenarios against the
emitter, and a shared standard-library verifier inspects the raw JSONL and the
output of the real `tract check --format json --src-hygiene strict`.

- TCK-01 through TCK-08 are required for every explicit in-process emitter.
- TCK-09 is required only for dynamic/non-invasive adapters. Its fixture and
  synthetic verification ship with the TCK; the five explicit reference
  emitters do not implement it for 0.1.
- A passing run certifies the tested language, runtime and mode on the fixed
  scenarios only. It does not prove correctness for every application stack,
  real external systems, uninstrumented code, or cross-process behavior. It
  does not prove global performance, full fidelity, or the absence of
  sensitive data, and a finite black-box suite cannot rule out hard-coding.
- CI runs all five languages for 01–08 plus the harness selftest on
  `ubuntu-latest`. On `windows-latest` it runs C# for 01–08 and Go, Python and
  TypeScript for 02 (no BOM, LF) and 03 (POSIX paths). Lua has no Windows
  runner. The TCK replaces the smoke gate only after all five reference
  emitters pass 01–08.

## Appendix A. Relationship to the existing reference collectors

`examples/emitters/` contains five single-file reference collectors that
predate this specification. They remain the starting point for each language,
but they are not automatically conforming: the TCK records every initial
failure, and each language is updated in its own change. The main known gaps
at the baseline are `close.err` on all five collectors, checkout-relative
source paths in Go, anonymous-function sources and sparse arrays in
TypeScript, `RunAsync` and `async void` handling in C#, and the explicit
`null` sentinel in Lua.
