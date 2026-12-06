# RFC 0002 — Tract Evidence 0.1

**Status:** Draft, with current Go reader behavior noted where relevant.

`tract-evidence/0.1` is the exchange format between a runtime evidence producer and the Tract checker. It records observed events, their scope and order, and whether the producer could observe a complete execution. [RFC 0001](spec.md) defines how executable contracts use these records to produce verdicts.

## 1. Framing and versioning

An evidence file contains one session encoded as UTF-8 JSON Lines. Each non-blank line contains exactly one JSON object. Blank lines are ignored. The first non-blank record must be the session's only `meta` record. Its `spec` must be exactly `tract-evidence/0.1`. Every record has a `type` of `meta`, `event`, or `close`. An unknown record type or unsupported format version is invalid. When exporting more than one session, write one file per session.

All required fields must be present, have the specified JSON type, and be non-null. Integer fields use plain JSON integers in decimal notation. Producers should use the exact field names below and unique JSON member names. The Go reader ignores unrecognized record fields. It also accepts duplicate member names. Its JSON decoder processes members in input order, so a later duplicate can replace or merge with the earlier value. Producers should avoid relying on either behavior.

## 2. Record fields

### `meta`

Exactly one per session.

| Field | Required | Type and meaning |
| --- | --- | --- |
| `type` | Yes | String `meta`. |
| `spec` | Yes | String `tract-evidence/0.1`. |
| `run_id` | Yes | Non-empty string identifying this session. |
| `sdk` | Yes | String identifying the producer, typically with its version. |
| `ts` | Yes | Session timestamp. The Go reader expects a signed 64-bit JSON integer. The checker uses `seq` for ordering and does not interpret the timestamp's unit or origin. |
| `degraded` | No | Array of event-name strings whose instrumentation could not reliably observe those events. Omission or an empty array declares no degraded names. |

Producers should omit `degraded` or write an array of event-name strings. For read compatibility, the Go reader treats `"degraded": null` like omission and decodes a null array element as an empty string. Such an element adds no dependency on a usable event name.

### `event`

One record per observed event, including each scope root and recorded spawn.

| Field | Required | Type and meaning |
| --- | --- | --- |
| `type` | Yes | String `event`. |
| `id` | Yes | Non-empty string unique across the entire session. |
| `trace_id` | Yes | String identifying the trace. Multiple scopes may belong to one trace. |
| `scope_id` | Yes | String identifying the scope within the session. Use the root event's `id`. |
| `seq` | Yes | Signed 64-bit JSON integer describing order within the scope. |
| `name` | Yes | String naming the observed fact, such as `order.process` or `payment.attempt`. |
| `kind` | Yes | String `scope` for a scope entry, `emit` for a recorded fact, or `spawn` for an async launch. |
| `parent_id` | No | Non-null string containing the event ID of the recorded parent. Omit it when no parent is known. |
| `data` | No | JSON object or `null`. Contains event-specific facts. |
| `err` | No | JSON object or `null`. Contains event-specific error details. An empty object is still an error object. |
| `src` | No | JSON object or `null` describing the call site (and optional call stack) that emitted the event. See below. |

The reader enforces non-empty `run_id` and event `id`. A scope containing events necessarily has a non-empty `scope_id`, because it equals the root event's `id`. The reader accepts an empty `sdk`, `trace_id`, or event `name`, and an empty `scope_id` on a close-only record. Producers should use non-empty values for these fields. An empty `parent_id` is read as a missing link during lineage evaluation.

### `event.src`

Optional call-site and call-stack metadata produced by an SDK collector. **This is the primary way an event records where it came from**: a contract reads the emit site from `event.src`, and `tract check --src-hygiene` enforces that the field is present and portable. Contract evaluation retains its order and verdicts, and the default event graph retains its event-based fold keys and weights. In the stack view, each event with recorded callers contributes one sample to an icicle of source locations. Bars are grouped by function and file, with the outermost caller on top. Bar labels use the repository-relative `file` as recorded, along with the function and any positive line shared by all visible samples.

| Field | Required | Type and meaning |
| --- | --- | --- |
| `file` | No | String, a repository-relative path using `/` separators. |
| `line` | No | Non-negative decimal JSON integer. `0` and omission both mean "unknown line" when backfilling. |
| `func` | No | String, the original function signature such as `(*RateLimiter).Allow(ctx, req)`. |
| `stack` | No | Array of caller stack frame objects ordered innermost-first (the immediate caller of the emit site first, moving outward toward the entry point). |
| `stack_truncated` | No | Boolean declaring whether `stack` was cut short (for example, by a depth limit). |

Each element of `stack` is a JSON object using the same optional fields as a single call site:

| Field | Required | Type and meaning |
| --- | --- | --- |
| `file` | No | String, a repository-relative path using `/` separators. |
| `line` | No | Non-negative decimal JSON integer. `0` and omission both mean "unknown line". |
| `func` | No | String, the original function signature. |

The top-level `file`, `line`, and `func` fields on `src` identify the emit site itself; `stack` lists its callers so producers should not repeat the emit site as `stack[0]`. Producers may capture `stack` selectively (for example, on key or error events), omit SDK or runtime wrapper frames, and cap frame depth; when outer frames are dropped by a cap, set `stack_truncated` to `true` so reviewers can distinguish a complete call chain from a truncated one. `event.src` takes precedence: when an event records `src`, nothing else contributes to its call site. A contract may still declare `anchors` as a compatibility path for evidence collected before `src` existed; that backfill only fills missing top-level `file`, `line`, and `func` fields, never overrides a recorded value, never modifies `stack`, and never takes part in a verdict. It is described in [Appendix A](spec.md#appendix-a-source-anchors-compatibility).

`src` may be omitted or `null`. When present it must be a JSON object; unknown additional fields are ignored by exact key. `file` and `func` (on `src` and on each `stack` frame) must be strings when present and non-null, and `line` must be a plain non-negative decimal integer within `int64` range; explicit `null` location members (including `line`) are treated as absent. A string `"84"`, a float `84.5`, an exponent `1e2`, a negative number and an out-of-range value are all input errors. `stack` may be omitted or `null`; when present it must be a JSON array of non-null JSON objects (unknown additional fields on a frame are ignored), and omission, `null`, and `[]` all mean no caller frames. `stack_truncated` may be omitted or `null`; when present it must be a JSON boolean. The Go reader validates `src`, `stack`, and `stack_truncated` according to these rules while preserving the original JSON line. Historical evidence without `src` or `stack` stays valid and renders as before.

Producers can choose the keys in `data` and `err` with the contract author. Preserve explicit null values for known null fields. Leave a field absent when its value was unavailable. The expression evaluator distinguishes these cases and compares JSON numbers exactly. To reference names in expressions, use dot-separated identifiers such as `payment.attempt` and field paths such as `provider.status`.

### `close`

At most one per scope.

| Field | Required | Type and meaning |
| --- | --- | --- |
| `type` | Yes | String `close`. |
| `trace_id` | Yes | String matching the trace of every event with this `scope_id`. |
| `scope_id` | Yes | String identifying the scope being closed. |
| `complete` | Yes | Boolean declaring whether the producer recorded the scope through completion. |
| `pending_async` | Yes | Non-negative JSON integer counting outstanding async work for the scope. The value must fit the Go reader's `int`. |
| `err` | No | JSON object or `null` describing a scope-level error. Informational in 0.1. The checker ignores it when computing verdicts, including `on_error`, which reads the trigger event's `err`. |

## 3. Scope membership, order, and lineage

- The checker groups records by exact `scope_id` across the session. Every `event` and `close` in that group must use the same `trace_id`. Sharing a trace or recording a parent link between scopes does not make events visible across scopes.
- Every scope with an event must have a root with `kind: "scope"` and `id` equal to `scope_id`. The contract selects scopes by the root's `name`. A `kind: "scope"` event with a different `id` is accepted as an ordinary event in that scope. To create a separate scope, give the entry event its own `scope_id` equal to its `id`. A close-only record cannot select a scope because it has no root.
- Within one scope, `seq` determines order. For strict ordering, a later event must have a greater `seq`. Equal values are simultaneous for ordering checks. Neither line order nor `meta.ts` breaks ties. The reader groups the whole session, so it can resolve a scope whose records were interleaved with another scope.
- For an async relationship checked by `async_from`, record the launch as `kind: "spawn"` and set `parent_id` on the target to that launch event's `id`. Put both in the same scope. The wire reader checks the type of `parent_id`. Missing or unmatched links are judged by the invariant when the scope and instrumentation support a lineage verdict.

## 4. Closure and degraded instrumentation

A scope is reliably closed only when its `close` has `complete: true` and `pending_async: 0`. Emit a reliable close once the producer has recorded all in-scope work, including async work relevant to the scope. When capture ends early or async work is still outstanding, record the actual closure state. With no `close`, the checker treats the scope as open and includes it in `missing_closure` if the contract selected it. An incomplete `close` leaves the scope open for inference while keeping it out of the missing-record count.

`meta.degraded` names instrumentation gaps across the whole session. List an event name when its observer did not attach or could not observe it reliably. Use exact names, including names for which no record was captured. A reliable close can prove absence only for a name with healthy instrumentation. An observed forbidden event or excessive count can still establish a violation on incomplete evidence. [RFC 0001](spec.md#4-evaluation-and-verdicts) defines how these signals affect verdicts.

A closure record is a producer assertion. The checker has no independent way to detect omitted events or an inaccurate `complete` declaration. Evidence producers are responsible for accurate coverage and for omitting or redacting sensitive application data before export.

## 5. Worked example

Save this session as `receipt.jsonl`. The root starts a checkout scope, the spawn starts the receipt job, and `receipt.sent` names that spawn as its immediate parent.

```jsonl
{"type":"meta","spec":"tract-evidence/0.1","run_id":"example-run","sdk":"example/0.1","ts":0}
{"type":"event","id":"checkout-1","trace_id":"trace-1","scope_id":"checkout-1","seq":1,"name":"checkout.process","kind":"scope"}
{"type":"event","id":"spawn-1","trace_id":"trace-1","scope_id":"checkout-1","seq":2,"name":"receipt.schedule","kind":"spawn"}
{"type":"event","id":"sent-1","trace_id":"trace-1","scope_id":"checkout-1","seq":3,"name":"receipt.sent","kind":"emit","parent_id":"spawn-1","data":{"channel":"email"}}
{"type":"close","trace_id":"trace-1","scope_id":"checkout-1","complete":true,"pending_async":0}
```

Save the matching executable contract as `receipt.tract.yaml`.

```yaml
spec: tract/0.1
scope: checkout.process
invariants:
  - id: receipt_lineage
    async_from: receipt.schedule
    target: receipt.sent
  - id: no_duplicate_receipt
    count: receipt.sent
    bound: '<= 1'
```

With the CLI built, `./tract check receipt.tract.yaml receipt.jsonl` reports both invariants as `PASS` and exits `0`. Removing the `close` record makes both checks `INSUF` and changes the exit code to `2`. Recording a second `receipt.sent` with a new `id` violates the count even without closure. For evidence with multiple scopes and errors, see the [order example](../examples/order-all.jsonl).

## 6. Invalid input and insufficient evidence

Invalid JSON, multiple values on one line, missing or repeated metadata, unsupported versions, missing required fields, wrong field types, duplicate event IDs, conflicting trace IDs within a scope, duplicate closes, negative `pending_async`, a malformed `src`, and an event-bearing scope without its root are input errors. `tract check` reports them with exit code `3`.

A missing `close`, incomplete closure, or degraded instrumentation can leave valid evidence insufficient for a particular check. Those cases go through contract evaluation and may yield `INSUF`. The format allows a session with only `meta`; without any matching scope the checker has no observations to exercise the contract.
