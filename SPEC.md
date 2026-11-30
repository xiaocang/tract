# Tract 0.1 Specification

This document is the normative reference for the Tract 0.1 formats, evaluation model, three-valued verdict semantics, and CLI exit codes.

## 1. Format Headers

Tract 0.1 defines three document formats, each identified by its `spec` field:

| Document | File convention | Required header |
| --- | --- | --- |
| Executable contract | `*.tract.yaml` | `spec: tract/0.1` |
| Behavior contract | `*.behavior.yaml` | `spec: tract-behavior/0.1` and `kind: behavior` |
| Evidence stream | `*.jsonl` | First record `type: "meta"` with `spec: "tract-evidence/0.1"` |

Missing, mistyped, legacy, mixed, or unsupported headers are invalid.

## 2. Behavior Contracts (`tract-behavior/0.1`)

A behavior contract is a single YAML mapping document with no duplicate keys. Allowed root keys:

- `spec` (required): string `"tract-behavior/0.1"`
- `kind` (required): string `"behavior"`
- `domain` (optional): string
- `rules` (required): non-empty sequence of rule mappings

Unexpected root keys emit file-level `ERROR` findings with code `unknown-field`, sorted by key name. An absent, mistyped, or unsupported `spec` emits a file-level `ERROR` finding with code `spec`.

Each rule mapping has:

- `id` (required): unique non-empty string
- `description` (required): non-empty string using uppercase RFC 2119 keywords (`MUST`, `MUST NOT`, `SHOULD`, `MAY`)
- `applies_to` is rejected with `ERROR` (`dependency-inversion`)
- Other unknown rule fields emit `WARN` (`unknown-field`)

`tract lint` exit codes:

| Code | Meaning |
| --- | --- |
| `0` | Zero errors (and zero warnings when `--strict` is set) |
| `1` | One or more errors, or one or more warnings with `--strict` |
| `3` | File I/O error, malformed YAML, duplicate YAML keys, multiple YAML documents, or CLI usage error |

## 3. Executable Contracts (`tract/0.1`)

An executable contract is a single YAML mapping document with no duplicate or unknown keys.

Root keys:

- `spec` (required): `"tract/0.1"`
- `scope` (required): non-blank scope event name
- `description` (optional): string
- `hit_policy` (optional): `"first"` (default when omitted) or `"unique"`
- `rules` (optional): sequence of decision rules
- `invariants` (optional): sequence of invariants

At least one rule or invariant is required. All rule and invariant IDs share one namespace, must match `^[a-z][a-z0-9_]*$`, and must be unique across both lists.

### 3.1 Rules

Each rule has:

- `id` (required)
- `when` (required): non-blank expression
- `requires` (optional): non-empty list of non-blank event names
- `forbids` (optional): non-empty list of non-blank event names
- `note` (optional): string

At least one of `requires` or `forbids` must be present.

### 3.2 Invariants

Each invariant selects exactly one primitive. `id` (required) and `when` (optional) are common to all primitives. Unknown keys (including YAML merge key `<<`), duplicate keys, explicit `null`, blank scalars, and empty sequences are rejected as invalid input. Operands that do not belong to the selected primitive are rejected.

| Primitive | Required operands | Additional action operands |
| --- | --- | --- |
| `requires` | Non-empty event list under `requires` | None |
| `forbids` | Non-empty event list under `forbids` | None |
| `precedes` | `precedes` with exactly two event names `[a, b]` | None |
| `preserve` | Non-empty field list under `preserve`, plus `from` and `to` event names | None |
| `count` | `count` event name and `bound` (`==`, `<=`, `>=`, `<`, or `>` followed by a non-negative integer fitting `int`) | None |
| `on_error` | `on_error` event name and at least one action | `requires`, `forbids`, or both as non-empty event lists |
| `async_from` | `async_from` spawn event name and `target` event name | None |
| `assert` | Non-blank boolean expression under `assert` | None |

## 4. Evidence Format (`tract-evidence/0.1`)

Evidence is a JSON Lines (`.jsonl`) stream. Blank lines are ignored; each non-blank line must contain exactly one JSON object.

### 4.1 Record Types

1. **`meta`** (must be the first non-blank record; exactly one per session):
   - Required: `type: "meta"`, `spec: "tract-evidence/0.1"`, `run_id` (non-empty string), `sdk` (string), `ts` (number).
   - Optional: `degraded` (list of event names whose instrumentation was degraded).
2. **`event`**:
   - Required: `type: "event"`, `id` (non-empty, session-unique string), `trace_id` (string), `scope_id` (string), `seq` (integer), `name` (string), `kind` (`"scope"`, `"emit"`, or `"spawn"`).
   - Optional: `parent_id` (string, non-null when present), `data` (object or null), `err` (object or null).
3. **`close`** (at most one per `scope_id`):
   - Required: `type: "close"`, `trace_id` (string), `scope_id` (string), `complete` (boolean), `pending_async` (non-negative integer).
   - Optional: `err` (object or null).

### 4.2 Scope Membership, Ordering, and Closure

- **Flat scopes**: Events are grouped by exact `scope_id`. A parent scope does not inherit events from a child `scope_id`.
- **Consistent trace ID**: Every `event` and `close` record sharing a `scope_id` must carry the same `trace_id`.
- **Scope root selection**: A scope's root is the event with `kind == "scope"` and `id == scope_id`. Every `scope_id` that has events must have a scope root. A contract selects all scope subtrees whose root `name` equals the contract's `scope`.
- **Sequence ties**: Events within a scope are ordered by `seq`. Equal `seq` values are simultaneous; JSONL line order never breaks ties. Strict ordering (`precedes`, `on_error` follow-up) requires strictly greater `seq`.
- **Closure proof**: A scope is reliably closed if and only if it has a `close` record with `complete == true` and `pending_async == 0`.
- **`missing_closure`**: Counts only selected scope subtrees (those matching the contract's `scope`) that have no `close` record.
- **`meta.degraded`**: Any `PASS` or `INSUF` verdict that depends on a degraded event name is downgraded to `INSUF`. An observed `FAIL` is preserved unless the primitive itself requires healthy instrumentation before declaring a failure (such as `async_from` or absence/lower-bound proofs).

## 5. Verdict Semantics and Exit Codes

Every rule and invariant produces one verdict: `PASS`, `FAIL`, or `INSUF` (insufficient evidence).

- **Precedence**: `FAIL` > `INSUF` > `PASS`.
- **Rules (`first` vs `unique`)**:
  - Under `hit_policy: first` (default), rules are evaluated in order per scope; the first matching rule applies to that scope, and later matching rules are preempted. If an earlier rule's `when` is unknown in a scope, later rules cannot claim that scope and record `INSUF`.
  - Under `hit_policy: unique`, matching more than one rule in any scope fails all rules.
  - Across the batch, each rule must match at least one scope to `PASS`; an unmatched or preempted-only rule is `INSUF`.
- **Invariants**: Evaluated independently across all selected scopes. If `when` is present, scopes where `when` is false are skipped, scopes where `when` is unknown record `INSUF`, and zero matching scopes across the batch gives `INSUF`.

### 5.1 Error (`on_error`) and Lineage (`async_from`) Verdicts

- **`on_error`**: Evaluated per `on_error` event with non-null `err`. Its `when` runs with event-local `err` bound to that error object. If `when` is unreadable for an error event in scope A while scope B matches and satisfies the action, the invariant is `INSUF` with a reason naming scope A. An observed action violation takes precedence (`FAIL`). A scope with no matching error is neutral when another scope exercises the check. The generic "never carried an error matching" reason is used only when no error triggered and no filter produced an uncertainty reason.
- **`async_from`**: Requires at least one `target` event, reliable closure (`complete == true` and `pending_async == 0`), and neither `async_from` nor `target` in `meta.degraded`; otherwise returns `INSUF`. On a closed, healthy scope, every `target` event (checked in `seq` order) must have a non-empty `parent_id` matching the non-empty `id` of a same-scope event with `name == async_from` and `kind == "spawn"`. Missing, unknown, wrong-name, wrong-kind, or cross-scope parents yield `FAIL`.

### 5.2 `tract check` Exit Codes

| Code | Meaning |
| --- | --- |
| `0` | All verdicts are `PASS` |
| `1` | At least one verdict is `FAIL` |
| `2` | No verdict is `FAIL`, and at least one verdict is `INSUF` |
| `3` | Invalid contract, invalid evidence, I/O error, or CLI usage error |

## 6. Expression Semantics

Expressions are three-valued: `true`, `false`, or `unknown` (missing or ambiguous data).

### 6.1 Three-Valued Boolean Truth Tables

Negation: `!true = false`, `!false = true`, `!unknown = unknown`.

Conjunction (`&&`):

| `A \ B` | `true` | `false` | `unknown` |
| --- | --- | --- | --- |
| **`true`** | `true` | `false` | `unknown` |
| **`false`** | `false` | `false` | `false` |
| **`unknown`** | `unknown` | `false` | `unknown` |

Disjunction (`||`):

| `A \ B` | `true` | `false` | `unknown` |
| --- | --- | --- | --- |
| **`true`** | `true` | `true` | `true` |
| **`false`** | `true` | `false` | `unknown` |
| **`unknown`** | `true` | `unknown` | `unknown` |

### 6.2 Values, Paths, and Comparisons

- **Absent key vs JSON `null`**: An absent key is unreadable (`unknown`). An explicit JSON `null` is a known null value (`== null` is `true`, `!= null` is `false`).
- **Bare event paths vs `exists(event)`**: A bare dotted path such as `a.b.c` resolves against the longest prefix matching an event present in the current scope subtree. If the whole path matches an event name, it evaluates to `true`; if absent, it is unreadable (`unknown`), not `false`. `exists(event)` returns `true` when `event` is present, `false` when absent in a reliably closed non-degraded scope, and `unknown` when absent in an open or degraded scope.
- **Repeated-event agreement**: Reading a field through a bare path across multiple occurrences of the same event requires all occurrences to have the field with equal values; conflicting values produce `unknown` (ambiguous).
- **Exact numeric comparison**: Numbers are parsed as exact rationals (`big.Rat`), avoiding IEEE-754 rounding drift.
- **Event-local `err` context**: Inside `on_error.when`, `err` and `err.*` read from the current error event's `err` object.

### 6.3 Arithmetic and Occurrence Functions

The shared `when` and `assert` grammar supports left-associative binary `+` and `-` (`add := unary (('+' | '-') unary)*`) evaluated with exact rationals (`big.Rat`), propagating the first unreadable operand left to right. A leading `-` combines only with an unsigned numeric literal (including inside `in [...]` lists); leading `+` and unary `-` on non-literals are invalid.

| Form | Semantics |
| --- | --- |
| `field(event, path)` | Reads `path` from `event.data` using repeated-event agreement. Missing event/field or degraded `event` is `unknown`; conflicting values are ambiguous (`unknown`). |
| `any(event, predicate)` | Evaluates `predicate` for each occurrence of `event`, binding `it.data` and `it.err` (omission or explicit JSON `null` resolves to `null`; `{}` is distinct from `null`; child paths through `null` or absent keys are `unknown`). One `true` predicate decides `true` even if other rows are `unknown`. With zero `true` predicates, any `unknown` predicate, incomplete closure, or degraded `event` yields `unknown`; otherwise `false` (including a closed, healthy empty set). |
| `followed_by(event, minimum)` | Valid only inside `any(...)`; `minimum` is a positive integer literal. Counts same-scope `event` occurrences with `seq` strictly greater than the bound occurrence's `seq`. Returns `true` once at least `minimum` exist (even on open or degraded evidence); otherwise `unknown` if the scope is unclosed or `event` is degraded, else `false`. |
| `sum(event, path)` | Exact rational sum of numeric `path` values across all occurrences of `event`. Requires reliable closure and non-degraded `event`. Empty closed set sums to `0`. Any missing, `null`, or non-numeric addend yields `unknown`. |
| `contains(text, fragment)` | Case-sensitive substring check on two strings (including empty `fragment`). Missing, `null`, or non-string operands yield `unknown`. |

- `it.data`, `it.err`, and `followed_by` bind to the nearest enclosing `any(...)` and are invalid outside `any(...)`.
- `err` and `err.*` are valid only in `on_error.when`.
- `assert` yields `PASS` for `true`, `FAIL` for `false`, and `INSUF` for `unknown` or non-boolean results.
- For degraded dependency checking, exact event names from `exists`, `count`, `field`, `sum`, `any`, and `followed_by` are tracked even when absent; bare dotted paths are resolved per subtree against events present in that subtree.

## 7. Example Binding

A behavior contract and its executable contract may be paired by shared filename stem (for example, `examples/order.behavior.yaml` and `examples/order.tract.yaml`) using identical rule/invariant IDs. Evidence for the pair (such as `examples/order-all.jsonl`) records raw facts (lookup results, line amounts, payment statuses, provider error messages, response body), and the checker computes sums, retry counts, and substring checks directly.
