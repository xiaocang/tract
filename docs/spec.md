# RFC 0001 — Tract 0.1

**Status:** Draft, implemented in part by the current proof of concept.

Tract checks whether recorded program behavior satisfies a contract. It evaluates a versioned executable contract against one evidence session and reports `PASS`, `FAIL`, or `INSUF` for each rule and invariant. This RFC defines the contract formats and evaluation model. [RFC 0002](evidence-protocol.md) defines the evidence format.

## 1. Inputs and responsibilities

| Document | File convention | Format identifier | Role |
| --- | --- | --- | --- |
| Behavior contract | `*.behavior.yaml` | `spec: tract-behavior/0.1`, `kind: behavior` | Describe requirements in prose and lint their wording. |
| Executable contract | `*.tract.yaml` | `spec: tract/0.1` | Define how to select scopes and decide requirements from evidence. |
| Evidence session | `*.jsonl` | First record has `type: "meta"` and `spec: "tract-evidence/0.1"` | Supply observed events and the information needed to judge completeness. |

The format identifiers are required. Missing, mistyped, legacy, mixed, or unsupported headers are invalid. The filenames are conventions. A behavior contract and an executable contract may share a filename stem and rule IDs for review. The checker takes the executable contract and evidence as its two inputs. The association with behavior prose is maintained by the author.

A test driver, SDK, or adapter records raw facts such as amounts, error objects, and response bodies. The checker derives counts, comparisons, and verdicts from those facts. Evidence collection and the accuracy of the producer's instrumentation are outside the checker. The same valid contract and evidence can be checked locally or by the composite GitHub Action.

## 2. Behavior contracts (`tract-behavior/0.1`)

A behavior contract is a single YAML mapping document with unique keys.

| Root key | Requirement |
| --- | --- |
| `spec` | Required string `tract-behavior/0.1`. |
| `kind` | Required string `behavior`. |
| `domain` | Optional string. |
| `rules` | Required non-empty sequence of rule mappings. |

Each rule has a unique, non-empty string `id` and a non-empty string `description` that uses uppercase [RFC 2119](https://www.rfc-editor.org/rfc/rfc2119) keywords such as `MUST`, `MUST NOT`, `SHOULD`, and `MAY`.

The reference `tract lint` reports the following schema findings. Unknown root keys are reported in key order.

| Code | Severity | Condition |
| --- | --- | --- |
| `spec` | `ERROR` | Missing, mistyped, or unsupported format identifier. |
| `kind` | `ERROR` | Missing or invalid `kind`. |
| `domain` | `ERROR` | Supplied `domain` is not a string. |
| `rules` | `ERROR` | Missing, empty, or non-sequence `rules`. |
| `rule-shape` | `ERROR` | A rule entry is not a mapping. |
| `rule-id` | `ERROR` | Missing, empty, or non-string rule ID. |
| `duplicate-id` | `ERROR` | A rule ID already appears in this document. |
| `description` | `ERROR` | Missing, blank, or non-string rule description. |
| `dependency-inversion` | `ERROR` | A rule supplies `applies_to`. |
| `unknown-field` | `ERROR` at the root, `WARN` in a rule | An unrecognized key. |

Beyond the schema and the exit codes in §6, the deterministic wording checks are defined by the implementation. The current catalog emits `ERROR` for `rfc2119-keyword` (no uppercase keyword) and `vague-term` (a catalogued vague term). It emits `WARN` for `rfc2119-lowercase` (non-uppercase keyword), `missing-condition` (no recognized trigger word), `implementation-leak` (a recognized implementation detail), `compound-rule` (more than two `MUST` tokens), and `long-rule` (more than 50 whitespace-delimited words). The [reference linter](../internal/lint/lint.go) defines the exact recognizers.

## 3. Executable contracts (`tract/0.1`)

An executable contract is a single YAML mapping document with unique, known keys.

| Root key | Requirement |
| --- | --- |
| `spec` | Required string `tract/0.1`. |
| `scope` | Required non-blank scope event name. |
| `description` | Optional string. |
| `hit_policy` | Optional `first` (default) or `unique`. |
| `facts` | Optional mapping of names to event fields for use in expressions (§5.3). An empty mapping or `null` declares no facts. |
| `predicates` | Optional mapping of names to scope-level boolean expressions for use in expressions (§5.4). An empty mapping or `null` declares no predicates. |
| `rules` | Optional sequence of decision rules. |
| `invariants` | Optional sequence of independent checks. |
| `scenario_coverage` | Optional per-recording scenario and comparison checks (§3.4). |
| `dialect` | Optional runtime dialect name (§3.3). Sugar invariants are expanded before the checks above apply. |
| `anchors` | Optional compatibility mapping of event name to anchor signature string; see [Appendix A](#appendix-a-source-anchors-compatibility). A native `event.src` is the main path. |
| `behavior_ref` | Optional list of `"<behavior file>#<rule id>"` references to the behavior rules this contract implements. Takes no part in verdicts; `tract lint` verifies every reference resolves. |

At least one rule or invariant is required. Their IDs share one namespace and must match `^[a-z][a-z0-9_]*$`.

Scope selectors and event-name operands in rules and invariant primitives accept non-blank strings. Use dot-separated identifier names such as `payment.attempt` throughout a contract so those names can also appear in expressions (see §5).

Use explicit keys and omit unused optional fields for portability. The stricter YAML validation in §3.2 applies to invariant mappings. At the root and in decision rules, the Go reader accepts YAML merge keys subject to known-field checks. A null or empty `hit_policy` selects `first`, and null `rules`, `invariants`, `requires`, or `forbids` is treated as omitted. Empty root sequences are allowed if the other sequence contains a check. A supplied empty decision-rule event list is invalid.

### 3.1. Decision rules

A rule has a required `id` and a non-blank `when` expression. It must specify `requires`, `forbids`, or both. Each supplied list must contain at least one non-blank event name. `note` is an optional string. The rule checks those event names over the entire matching scope.

### 3.2. Invariants

Invariants that share a condition may be grouped under a single `when`:

```yaml
invariants:
  - when: "exists(pay.submit)"
    rules:
      - id: one_payment
        count: pay.submit
        bound: "<= 1"
      - id: no_refund
        forbids: [pay.refund]
```

Each entry under `rules` is an independent invariant with the group's condition.
A group has exactly `when` and a nonempty `rules` list. Nested groups and
`when` on a grouped invariant are rejected. Groups are expanded before dialect
sugar, so grouped invariants may use either kernel primitives or dialect sugar.

A condition that is used by rules in different places, or that is too long to
repeat, can be named once with a predicate (§5.4) and referenced by that name:

```yaml
predicates:
  clean_run: "exists(parse.done) and not any(load, it.err != null)"
rules:
  - id: no_load_errors
    when: clean_run
    forbids: [load.error]
```

A bare name that matches a declared predicate stands for its expression; a bare
name that matches nothing declared is read as an event name, so `when: clean_run`
with no such predicate waits on an event of that name and reports `INSUF` naming
it. Declare the predicate rather than relying on that interpretation. A bare name
that happens to be an event present in the evidence is worse than that: the
condition then holds wherever the event occurs, so the rule keeps deciding and
nothing in the output suggests the name was meant as a predicate. Write event
names where an event is meant and predicates where a condition is meant.

An invariant has a required `id`, an optional `when` expression, and exactly one primitive. Unknown keys (including YAML merge key `<<`), duplicate keys, explicit nulls, blank scalars, empty sequences, and operands outside the selected primitive are invalid.

| Primitive | Operands | What it checks |
| --- | --- | --- |
| `requires` | Non-empty list of event names. | Every named event occurs. |
| `forbids` | Non-empty list of event names. | Every named event is absent. |
| `precedes` | Exactly two event names `[a, b]`. | One occurrence of each is needed. `a.seq < b.seq` passes, reverse order or a tie fails, and missing or repeated occurrences give `INSUF`. |
| `preserve` | Non-empty list of field names, plus `from` and `to` event names. | One occurrence of each event is needed. Compare the named top-level keys of their `data` objects. Different observed values fail. Missing keys or missing or repeated events give `INSUF` unless another field establishes a failure. |
| `count` | Event name and `bound` as a string with `==`, `<=`, `>=`, `<`, or `>` followed by a non-negative integer fitting the checker's `int`. | Check a bound on occurrences. An observed excess can fail before closure. A shortfall needs reliable closure and healthy instrumentation to fail. A pass needs both. |
| `on_error` | Event name and at least one of `requires` or `forbids`, each supplied as a non-empty event list. | Check events strictly after each matching error occurrence. |
| `async_from` | Spawn event name and `target` event name. | Check the immediate parent of every observed target occurrence. |
| `assert` | Non-blank expression. | `true` gives `PASS`, `false` gives `FAIL`, and an unknown or non-boolean result gives `INSUF`. |

The `count` invariant treats a count as final only after reliable closure. This applies even when an observed count already satisfies a `>=` or `>` bound and later events could only increase it.

For `on_error`, the triggering event must carry a non-null `err` object. The optional `when` is evaluated for each error event, with `err` bound to that occurrence. An unknown filter contributes `INSUF`. A known `false` skips the occurrence. Follow-up checks use only same-scope events whose `seq` is strictly greater than the trigger's. At least one error must exercise the invariant across the selected scopes to pass.

Scopes with no matching observed error are neutral, including scopes that are still open, provided no error filter was unknown. Closure can still matter for an observed trigger when a required or forbidden follow-up is absent.

For `async_from`, the scope must be reliably closed, the target must occur at least once, and instrumentation for both names must be healthy. Otherwise the scope contributes `INSUF`. With those conditions met, each target must have a non-empty `parent_id` equal to the `id` of a same-scope event whose name matches `async_from` and whose `kind` is `spawn`. A missing, unknown, wrong-name, wrong-kind, or cross-scope parent fails the check. The invariant uses the recorded link and does not compare the parent and target `seq` values.

### 3.3. Dialects and sugar

A dialect describes a runtime or execution model, not a programming language or test framework. Language differences belong in the SDK that produces `event.src`; test-runner differences belong in the producer that writes evidence. A dialect is external data, loaded from the built-in `dialects/*.yaml` files or from `--dialect-dir`, and adds three optional things to a contract:

| Dialect key | Meaning |
| --- | --- |
| `sugar_primitives` | Named sugar invariants and the kernel primitive each one expands to. |
| `anchor_pattern` | Optional source anchor regular expression, used only by the compatibility path in [Appendix A](#appendix-a-source-anchors-compatibility). |
| `default_timing` | Display-only producer metadata. It never reaches the checker. |

A dialect can never change the verdict rules. It cannot add a primitive, and `desugar_to` must name one of the eight kernel primitives in §3.2. A contract that declares `dialect` has its sugar invariants expanded into those primitives, and the expanded document must still pass every rule in §3.2.

The built-in dialects are `core`, `service` and `e2e`. They mainly carry `default_timing` and the default anchor pattern; `service` adds `rpc_lineage`, which fixes the worker request and response event names. Built-in sugar must fix a domain constant or a combination and never rename one kernel primitive, so write `precedes`, `count` and the other primitives directly. A directory passed with `--dialect-dir` adds to or overrides those names; it never replaces the built-ins, so an existing contract keeps running when the flag is dropped.

A sugar invariant may carry only `id`, an optional `when` and exactly one sugar key. Any other key - a typo, a kernel operand or a second sugar - is a contract error, so desugaring can never quietly drop a key. A sugar with declared parameters takes a mapping of exactly those parameters; a sugar with no parameters takes an empty mapping `{}`. Placeholders are whole values (`from: "$phase"`), never string interpolations, and parameters are typed `string` or `string_list`. A `string` parameter fills a scalar field or one list element; a `string_list` parameter fills a whole list field.

```yaml
spec: tract/0.1
scope: order.flow
dialect: service
invariants:
  - id: worker_lineage
    when: "exists(service.worker.request)"
    rpc_lineage: {}
```

That invariant is exactly equivalent to `async_from: service.worker.request` with `target: service.worker.response`. Sugar is an authoring convenience inside one runtime; the kernel remains the only thing that decides a verdict. A sugar name may not reuse a kernel key (`id`, `when`, `requires`, `forbids`, `precedes`, `preserve`, `from`, `to`, `count`, `bound`, `on_error`, `async_from`, `target`, `assert`), and a sugar may not expand into another sugar.

Source traceability is carried by a native `event.src` on each emitted event, and `--src-hygiene` enforces it: `portable` rejects absolute paths, backslashes and `.`/`..` segments, and `strict` additionally requires every `emit` event to name its source. Contracts written before `event.src` existed may map event names to signatures with `anchors`; that mapping is a compatibility path kept in [Appendix A](#appendix-a-source-anchors-compatibility) and does not change how a contract is written today.

A contract and a dialect file are each exactly one YAML document. A second document is a contract or configuration error (exit code `3`) rather than silently ignored, including when the desugar pass re-encodes the contract. `dialect` must be a string: `dialect: 123` is rejected instead of being coerced to text. Anchor value typing and the `anchors`-requires-`dialect` rule stay in [Appendix A](#appendix-a-source-anchors-compatibility), where they remain normative.

`behavior_ref` links an executable contract to the prose it implements without letting the prose decide anything. Each entry names a behavior contract file and one rule id in it, separated by `#`, resolved relative to the executable contract. `tract check` and `tract graph` ignore the field: the same contract and evidence produce the same exit code, verdicts and JSON check report with or without it. `tract lint` validates references, and `tract coverage` validates and uses them to bind behaviors to executable contracts. The linter distinguishes three reference errors:

| Code | Meaning |
| --- | --- |
| `behavior-ref-file` | The named behavior contract does not exist. |
| `behavior-ref-missing` | The file exists, but no rule in it has that id. |
| `behavior-ref-unreadable` | The file exists but will not parse, so the reference cannot be decided. |

Every bad entry in a contract is reported in one run rather than stopping at the first, so one edit fixes them all. The behavior contract is the only authority for rule ids: an executable contract may only reference ids, never define them.

The [source example](../examples/source/source.tract.yaml) is a `service` contract checked against evidence whose emitted events carry a native `src`. A contract that instead uses the compatibility mapping from [Appendix A](#appendix-a-source-anchors-compatibility) is shown in the [anchors example](../examples/source/anchors.tract.yaml). The [order example](../examples/order.tract.yaml) carries a `behavior_ref` pointing at [order.behavior.yaml](../examples/order.behavior.yaml).

### 3.4. Scenario coverage

Use `scenario_coverage` for test-backed contracts that expect one selected
scope per case. It applies automatically when declared. To require the
declaration in CLI or CI, use `--require-scenario-coverage` or the Action
input `require-scenario-coverage`.

- `expected` is a non-empty list of distinct, non-blank strings supplied
  independently of the evidence run.
- `discriminator` is a `{from, path}` operand like a fact binding. Every
  selected scope must close reliably and contain exactly one event with that
  name and a non-blank string at that data path. The recorded IDs must match
  the declared set exactly, once per ID.
- Optional `comparisons` pairs an `expected` and an `observed` operand in each
  entry. Both distinct operands are required in every selected scope. Each
  reads one event occurrence and one dotted data path. Equality is recursive
  and type-preserving, using the same comparison as `==`. Explicit null
  compares as a value. A missing operand is insufficient evidence.
- Missing scenarios, missing or repeated operand events, missing fields,
  degraded instrumentation and unreliable closure yield `INSUF` unless a
  failure is also observed. Unexpected or duplicated scenario IDs, invalid
  recorded discriminator values and unequal comparisons yield `FAIL`.

The `scenario-coverage` verdict precedes evaluation of rules and invariants.
If the gate does not pass, their verdicts report insufficient evidence
without evaluating their conditions. Each evidence file is checked
independently. For batch checks, an evidence file participates in a contract
when it contains that contract's scope, as with contracts without
`scenario_coverage`.

See the [test-backed authoring pattern](patterns.md#test-backed-contracts) for a
complete recorder and contract.

## 4. Evaluation and verdicts

1. Select every scope whose root event name equals the contract's `scope`. Each check reads only the events with that scope's exact `scope_id`.
2. Evaluate decision rules per scope. With `first`, only the first rule whose `when` is true can apply, provided every earlier condition was known false. An earlier unknown condition prevents a later true condition from claiming the scope. A rule that only matched after a selected rule was preempted. With `unique`, every true condition is a match, and multiple matches in any scope fail all decision rules.
3. Evaluate invariants independently. A false `when` skips a scope and an unknown `when` contributes `INSUF`. The `on_error` primitive evaluates its filter per error occurrence as specified above.
4. Aggregate each rule or invariant across the selected scopes with precedence `FAIL` > `INSUF` > `PASS`. Unexercised checks give `INSUF`, including checks with no selected scopes and rules with only preempted matches.

Under `unique`, an unknown condition contributes `INSUF` to its own rule. It does not block a different rule with a known true condition from being evaluated and potentially passing. Only two or more known true conditions in the same scope establish a uniqueness violation.

A reliable close record and healthy instrumentation for the event name are required to prove absence. For `requires`, a missing event with that proof yields `FAIL`, otherwise it yields `INSUF`. For `forbids`, an observed event yields `FAIL`, and its absence needs that proof to pass. The same rules apply to the eligible follow-ups of an `on_error` check. See [scope closure and degraded instrumentation](evidence-protocol.md#4-closure-and-degraded-instrumentation).

A verdict that references a degraded event becomes `INSUF` unless a failure has already been established. This includes primitive operands and exact event names in `exists`, `count`, `field`, `sum`, `any`, and `followed_by`. Bare dotted paths contribute the event prefixes resolved against the selected scopes. Checks that need reliable evidence to establish a failure, such as a missing required event or `async_from`, apply that requirement before deciding the verdict.

The checker records an outcome for each selected scope. `evaluated` carries a `PASS`, `FAIL`, or `INSUF` status; `not_matched`, `unevaluable`, and `preempted` carry no status. A false condition is `not_matched`; an unknown condition is `unevaluable`; under `first`, a condition that is true or unknown after an earlier match is `preempted`. For `on_error`, a scope with no matching error is `not_matched`, or `unevaluable` if a filter could not be decided and no trigger matched. An aggregate verdict can differ from an individual outcome, including when a uniqueness conflict fails all decision rules. Degraded dependencies downgrade evaluated outcomes unless that scope already failed.

Outcome event references identify evidence read while deciding each scope. Named primitive operands contribute their own roles; expression reads carry `when` and `assert`, even when the expression was false or unresolved. For `on_error`, a matched error trigger carries `error` and the filter's reads carry `when`, so one event can carry both; eligible follow-ups carry their own roles. For `async_from`, they identify linked spawns and targets on a pass or the failing target on a failure. Per-scope outcomes and their references are serialized in the `tract-check/0.1` document as described in section 6.

If `payment.attempt` is degraded and never appears in the selected scopes, the bare path in `payment.attempt.status == 503 || other.ok` cannot register that dependency. With `other.ok` true, the expression can support a `PASS`. Using `field(payment.attempt, status)` in the same expression registers the exact event name and makes the otherwise passing verdict `INSUF`. Use explicit functions such as `field` and `exists` when the dependency must be tracked even without an observed event.

The contract's `scope` selector is not itself a dependency. Listing the scope root's name in `meta.degraded` does not downgrade a verdict that only reads other event names, because a scope root that was recorded is still evidence that the scope ran. If a rule or invariant names the scope root as an operand, or reads it through `exists` or `field`, that reference makes the degraded name count. To downgrade an otherwise passing verdict when the producer reports degraded scope capture, explicitly reference the scope root, for example with `exists(order.process)`.

## 5. Expressions

`when` and `assert` share a closed expression language. Operators in descending precedence are `!` (`not`), `+` and `-`, comparisons (`==`, `!=`, `>`, `>=`, `<`, `<=`, `in`), `&&` (`and`), and `||` (`or`). Parentheses group expressions. Arithmetic is left-associative. A comparison accepts at most one comparison operator at its level, so `a < b < c` is a syntax error.

The word operators are lowercase. `not (x in [1, 2])` negates a comparison. In `not in [true]`, `not - 1`, and `not and true`, `not` names an event. `not (or)` negates the presence of the event named `or`. Dotted paths such as `job.not` and event-name arguments such as `count(not)` also keep their usual meaning.

### 5.1. Literals

| Literal | Syntax |
| --- | --- |
| String | `'...'` or `"..."`. The opening quote determines the closing quote. The other quote is allowed inside the string. Backslashes are ordinary characters and cannot escape the delimiter. These rules apply after decoding the YAML scalar. |
| Number | One or more ASCII digits, optionally followed by `.` and zero or more digits. A preceding `-` token makes a negative literal. `0`, `2.`, `0.5`, and `-2.5` are valid. A missing leading digit, scientific notation, a leading `+`, and unary `-` on a non-literal are invalid. |
| Boolean or null | `true`, `false`, or `null`. |
| List | Comma-separated literals in brackets, such as `[1, 'ready', null]`. An empty list, nested lists, and a trailing comma are allowed. A member may be parenthesized, but must still be a literal. Paths, function calls, and computed members are invalid. |

### 5.2. Operators and types

| Operator | Evaluation |
| --- | --- |
| `+`, `-` | Exact rational addition or subtraction. Both operands must be numeric. Unknown or non-numeric operands produce `unknown`. |
| `<`, `<=`, `>`, `>=` | Exact rational ordering. Both operands must be numeric. Unknown or non-numeric operands produce `unknown`. |
| `==`, `!=` | Equality and its negation. Numbers compare as exact rationals (`1 == 1.0`). Arrays compare element by element in order. Objects compare recursively by key and value, independent of key order. Different types compare unequal (`1 == "1"` is `false`). An unknown operand produces `unknown`. |
| `in` | Tests whether the left operand equals any element of the right-hand list using the equality rules above. An unknown operand or a right-hand value that is not a list produces `unknown`. |

Boolean expressions use `true`, `false`, and `unknown`. Negation preserves `unknown`. Conjunction yields `false` if either side is false and `true` only when both sides are true. Disjunction yields `true` if either side is true and `false` only when both sides are false. All other combinations yield `unknown`.

A non-boolean value is `unknown` in a predicate, including a `when`, an `assert`, an operand of `!`, `&&`, or `||`, and the predicate in `any`. The surrounding boolean operator can still decide a result, as in `false && 1`, which is `false`.

### 5.3. Paths and built-in functions

A declaration such as `facts: {order_total: {from: order.accepted, path: totals.amount}}` lets `order_total` read `data.totals.amount` from the one `order.accepted` event in the current scope. The same scope supplies the fact inside `any` and `on_error.when`. Only a bare expression operand resolves to a fact.

Each declaration requires two strings, `from` and `path`. `from` is a non-blank event name matched verbatim. Each dot-separated `path` segment matches `[A-Za-z_][A-Za-z0-9_]*` and selects an object key. Fact names follow the rule ID grammar. The operator words, literal names, `it`, `err`, and built-in function names are reserved. Duplicate keys and YAML merge keys are invalid in the facts mapping and its declarations.

The built-in names `min`, `max`, and `abs` are reserved for facts and predicates. Contracts that used these names before these functions were added must rename those declarations.

A built-in function that takes an event name rejects an argument that exactly matches a declared fact name. For example, declaring `mode` makes `count(mode)` invalid. The restriction applies only to event-name arguments in expressions. `scope`, `from`, and `requires` still name events, `field(input, mode)` reads the field named `mode`, and `mode.sub` follows the ordinary dotted-path lookup below.

A fact can read a single observation before closure. A missing source, a missing key, or a path through a non-object gives `unknown`. A repeated source gives `unknown` even when every occurrence agrees. A JSON `null` at the leaf is a known value. This three-valued result follows the ordinary Boolean rules: `true || ambiguous_fact` is still `true`, while `ambiguous_fact == 1` is `unknown`. Referencing a fact registers its exact source as a degraded-instrumentation dependency even when the event is absent (§4).

A bare dotted path uses the longest prefix that matches a recorded event name in the current scope. If the entire path is the event name, it is `true` when present and `unknown` when absent. A remaining path reads from that event's `data` object. When an event occurs more than once, every occurrence must provide the field and agree on its value. Missing fields and conflicting values are unknown. An explicit JSON `null` at the leaf is a known value and compares equal to `null`. Event name and field path arguments to functions are dot-separated identifiers, with each segment matching `[A-Za-z_][A-Za-z0-9_]*`.

| Form | Result |
| --- | --- |
| `exists(event)` | `true` for an observed event. On a miss, `false` requires reliable closure and healthy instrumentation for the name, otherwise `unknown`. |
| `count(event)` | Number of occurrences. Requires reliable closure and healthy instrumentation for the name. |
| `field(event, path)` | Reads `event.data` using repeated-event agreement. A missing event or field, conflicting values, or degraded instrumentation yields `unknown`. |
| `any(event, predicate)` | Evaluates the predicate per occurrence with `it.data` and `it.err` bound to that occurrence. One `true` decides `true`. Otherwise a false result requires reliable closure, healthy instrumentation for the name, and no unknown predicate results. A closed, healthy empty set returns `false`. |
| `followed_by(event, minimum)` | Inside `any`, counts occurrences of `event` with `seq` strictly greater than the bound occurrence's. The positive integer literal `minimum` is satisfied once enough occurrences are observed. With a shortfall, `false` requires reliable closure and healthy instrumentation for the name, otherwise `unknown`. |
| `sum(event, path)` | Exact sum of the numeric field values. Requires reliable closure and healthy instrumentation for the name. The empty set sums to zero. Missing, null, or non-numeric fields yield `unknown`. |
| `min(event, path)` | Exact minimum of the numeric field values. Requires reliable closure and healthy instrumentation for the name. An empty set or a missing, null, or non-numeric field yields `unknown`. |
| `max(event, path)` | Exact maximum of the numeric field values. Requires reliable closure and healthy instrumentation for the name. An empty set or a missing, null, or non-numeric field yields `unknown`. |
| `abs(value)` | Exact absolute value of a numeric expression. An unknown or non-numeric operand yields `unknown`. |
| `contains(text, fragment)` | Case-sensitive substring test. An empty string fragment is valid. Missing, null, or non-string operands yield `unknown`. |
| `failed(event, ...)` | Takes one or more event names and is exactly `any(e1, it.err != null) or any(e2, it.err != null) or ...`. An occurrence with a non-null `err` decides `true` before closure. Otherwise `false` requires reliable closure and healthy instrumentation for every name, else `unknown`. Each name registers as a degraded-instrumentation dependency. |

`it.data`, `it.err`, and `followed_by` bind to the nearest enclosing `any`. At the occurrence level, an absent or null `data` or `err` resolves to `null`, an empty object is a distinct value, and a child path through null or an absent key is unknown. `err` and `err.*` are valid only inside `on_error.when`.

### 5.4. Named predicates

A declaration such as `predicates: {graph_ok: "not failed(parse, load) and not graph_error"}` lets a bare `graph_ok` operand stand for that expression wherever an expression is allowed, including inside `any`, inside `on_error.when`, and in another predicate. A predicate always evaluates against the current scope, so it reads the same value inside `any` and `on_error.when` as at the top level.

Each value is a non-blank expression string. Predicate names follow the rule ID grammar, share the reserved words of facts (§5.3), and must not equal a declared fact name. Duplicate keys and YAML merge keys are invalid. As with facts, an event-name argument to a built-in function must not equal a declared predicate name.

A predicate body is a scope-level expression. Outside a nested `any`, it must not use `it.*`, `err`, `err.*`, or `followed_by`. A predicate may reference facts and other predicates in any declaration order, but the references must form a DAG; a self or mutual reference is a contract error. Every declared predicate is compiled, whether or not a rule or invariant uses it.

A reference yields the predicate's three-valued result. A non-boolean body, such as `count(e)`, yields `unknown`. A rule or invariant that references a predicate registers every event its body depends on, transitively through nested predicates, as a degraded-instrumentation dependency (§4).

## 6. CLI and CI

Run the binary against the repository's [order contract](../examples/order.tract.yaml) and [evidence](../examples/order-all.jsonl). The [behavior contract](../examples/order.behavior.yaml) documents the associated requirements. The two scopes cover order rejection and successful checkout, and the checks derive totals, later attempt counts, and response checks from raw event fields.

```sh
go build -o tract ./cmd/tract
./tract lint --strict examples/order.behavior.yaml
./tract check examples/order.tract.yaml examples/order-all.jsonl
```

| Exit code | `tract check` | `tract lint` |
| --- | --- | --- |
| `0` | Every verdict is `PASS`. | No errors, and no warnings with `--strict`. |
| `1` | At least one verdict is `FAIL`. | Errors, or warnings with `--strict`. |
| `2` | At least one verdict is `INSUF` and none is `FAIL`. | Unused. |
| `3` | Invalid contract or evidence, file I/O error, or CLI usage error. | Malformed YAML, duplicate keys, multiple YAML documents, file I/O error, or CLI usage error. |

The linter accepts `tract lint [--strict] <behavior.yaml>...`. Both commands write human-readable reports by default. The `check` report includes `missing_closure`, which counts selected scopes that lack a `close` record. The human layout and diagnostic wording are outside the stable CLI contract.
`tract check --format tree` renders one merged event tree for the selected scopes. Each scope keeps only the events an effective check referenced plus their ancestors; a scope with no references keeps its whole tree. The retained events are inserted as one stream in recorded `seq` order, so steps keep their actual order, and scopes fold together on event name, kind, and error presence: a shared next step merges, a differing one becomes a fork. A linear chain reads as `a → b → c`, and a step that every scope of its predecessor also took stays at the same depth behind `→`; only a fork or a scope ending there indents further. Each event shows its name, a non-`emit` kind such as `(scope)`, an `err` marker, the worst status, and the number of scopes it stands for. Indented notes list the fields all those scopes agree on (`data` and `err`) and `refs` as `check(role+role)`, merging one check's roles and putting failing checks first. Every failing scope that ends at a node reports its own `reason` there. A fork labels its edges with the checks only that branch ran and the field that separates the most branches; a value that both same-named alternatives share is left off, since the `err` marker and their notes already separate them. Notes wrap at 80 columns with a hanging indent that keeps the tree guides. Trimmed events collapse into a `... N more event(s)` last child, and checks that never ran in a selected scope are listed under `uncovered:`. The tree is display-only: verdicts, exit codes and the `--format json` document are unchanged.

`tract check --format json` writes one machine-readable document instead. Automation should prefer it over parsing the text:

```json
{
  "spec": "tract-check/0.1",
  "contract": "contracts/service.tract.yaml",
  "code": 1,
  "evidence": [
    {
      "path": "evidence/run.jsonl",
      "scope": "order.flow",
      "code": 1,
      "events": 6,
      "scopes": 2,
      "missing_closure": [],
      "rules": [
        {
          "id": "pass_exits_zero",
          "kind": "rule",
          "status": "FAIL",
          "reason": "scope checkout_b: required event \"exit.zero\" never appeared",
          "trace_id": "trace-2",
          "scope_id": "checkout_b",
          "violations": [
            {
              "scope_id": "checkout_b",
              "trace_id": "trace-2",
              "reason": "scope checkout_b: required event \"exit.zero\" never appeared"
            }
          ],
          "scopes": [
            {
              "scope_id": "checkout_a",
              "trace_id": "trace-1",
              "state": "not_matched"
            },
            {
              "scope_id": "checkout_b",
              "trace_id": "trace-2",
              "state": "evaluated",
              "status": "FAIL",
              "reason": "scope checkout_b: required event \"exit.zero\" never appeared"
            }
          ],
          "diagnostics": [
            {
              "code": "EVENT_ABSENT",
              "scope_id": "checkout_b",
              "trace_id": "trace-2",
              "event": "exit.zero",
              "message": "scope checkout_b: required event \"exit.zero\" never appeared"
            }
          ]
        }
      ]
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `spec` | `tract-check/0.1`. The document version, separate from the contract and evidence versions. |
| `contract` | The contract path as given on the command line. |
| `code` | The exit code the command returns. |
| `evidence` | One entry per evidence file, in argument order. `missing_closure` and `rules` are always arrays. |
| `evidence[].code` | That file's own exit code; `code` at the root is the most severe across files. |
| `rules[].scope_id`, `rules[].trace_id` | The first scope that broke the check, not the first selected scope. Absent when nothing broke it. |
| `rules[].violations` | Every scope that broke the check, each with the reason recorded for that scope. Present only on `FAIL`. |
| `rules[].diagnostics` | Structured reasons, including a `code` and `message`, with scope, trace, event, path or expression when available. Observed business values are omitted by default; `--show-values` opts in. |
| `rules[].scopes` | This rule's or invariant's result in every selected scope, in contract order. Omitted when no scope was considered. See `state` below. |
| `rules[].scopes[].state` | `evaluated` (the primitive ran; `status` is set), `not_matched` (`when` was readable and false, or the branch was preempted but does not apply), `preempted` (`when` held or could not be decided after `hit_policy: first` selected an earlier branch), or `unevaluable` (the evidence could not decide `when`). Every state but `evaluated` is an unchecked scope, not a pass. |
| `rules[].scopes[].policy_violation` | A scope-wide hit-policy conflict, with its scope, trace, and reason. It is present on every rule affected by a `unique` conflict, including rules whose `when` did not match. |
| `rules[].scopes[].events` | Event references with a `role`: `when` and `assert` identify evidence read during expression evaluation; `required`, `forbidden`, `count`, `before`, `after`, `from`, `to`, `spawn`, `target`, and `error` identify primitive operands. A successful `any` records its first matching occurrence and evidence read by that match. References are context, not an assertion that an event caused a violation. Missing events have no reference. |

The exit codes are the same in every format, so a script can branch on the code and read the document only when it needs to know which rule and which scope to look at. Every exit code `3` case writes no document: a usage error, an invalid contract, unreadable evidence, or a failed `--svg` write reports on stderr instead. The document is only written once the whole command has succeeded, so its root `code` is always the exit code the process returns.

`tract check` takes its contract first and then one or more evidence files, with `--svg <path>`, `--dialect-dir <dir>` and `--format <text|tree|json>` allowed in any position and in either `--flag value` or `--flag=value` form. A missing value, a blank value, an unknown flag and a repeated flag are usage errors. A declared `dialect`, and any `anchors` it validates, is loaded even without `--svg`, so `check` never accepts a contract it cannot desugar. `--dry-run --explain` reports static dependencies; with evidence, `--explain` also marks dependencies observed during evaluation. An observed read is not proof that it caused a verdict. `tract graph` stays in pure evidence mode: it takes evidence files and `-o <graph.svg>` only, and never reads a contract or a dialect.

For multiple contracts, use repeated `--contract <path>` and `--evidence <path>` arguments. Each input file is checked independently against contracts whose root scope it contains; raw reports for other files remain available in JSON with `matched: false`. If no file contains a contract's scope, the batch is insufficient. Repeated files and repeated `(run_id, scope_id)` across files are input errors, including when trace IDs differ; separate runs with the same scope ID remain independent. Batch results use `--format text` or `--format json`, and accept `--dialect-dir`, `--show-values`, and `--src-hygiene portable|strict`. All evidence is loaded and validated before SVG output; hygiene violations exit 3 with file and line diagnostics (on stderr in JSON mode). `--svg-dir <dir>` creates the directory and writes one SVG for every matched contract/evidence pair, plus `manifest.json` containing an array of `contract`, `evidence`, and `svg` paths. Filenames include a digest of both normalized input paths. Existing outputs may be replaced on rerun; all output paths are checked against inputs before writing, and each SVG is written atomically. The manifest is written only after all SVGs succeed. Exit codes are 0 for all PASS, 1 for any FAIL, 2 for insufficiency without FAIL, and 3 for an input or execution error.

## Appendix A. Source anchors (compatibility)

This appendix is normative. It records the `anchors` and `anchor_pattern` mechanism, which remains supported so that contracts written before native `event.src` keep running unchanged. A new contract should carry a native `event.src` on each emitted event and rely on `tract check --src-hygiene` (§6) instead of reaching for anchors.

`anchors` maps an event name to a source signature parsed with the dialect's `anchor_pattern`, for example `src/edge/rate_limit.go::(*RateLimiter).Allow:84`. Anchors and `event.src` are display overlays: they never reach `checker.Check`, never change a verdict, a weight or a fold key. A native `event.src` always wins; an anchor only fills the fields the evidence left empty, and an anchor that does not match the pattern is ignored rather than failed.

Omitting `anchor_pattern` in a dialect inherits `^(?P<file>.+?)::(?P<func>.+?)(?::(?P<line>[0-9]+))?$`.

Every anchor value must be a string: `anchors: { work: true }` is rejected instead of being coerced to text. `anchors` needs a `dialect`, and the JSON Schema and the checker both reject `anchors` without one, even when the mapping is empty.

`anchors` is an overlay, not a checker input: dropping every anchor from a contract may change what the SVG displays but never changes an exit code, a verdict or a `--format json` document.
## Behavior coverage

`tract coverage` reports coverage of the explicitly supplied behavior files:

```sh
tract coverage --behavior order.behavior.yaml \
  --contract order.tract.yaml --evidence shard.jsonl --format json
```

Repeat each input option to provide more files. Every `behavior_ref` is
validated, including references outside the supplied behavior files; valid
external references are listed separately and do not expand the denominator.
The binding is contract-wide: all rules and invariants in a referenced contract
are obligations for each behavior it references. This does not imply a
check-level relationship.

Each behavior is classified as `UNBOUND`, `VIOLATED`, `INSUFFICIENT`,
`UNEXERCISED`, or `VERIFIED`. Failures take precedence over insufficient
evidence and unexercised checks. A check must execute in at least one matching
scope; a passing check does not satisfy a different check. An actual failure or
evidence gap in any relevant scope remains visible even when another scope
passes. With no evidence, bound behaviors are insufficient.

Binding is bound behaviors divided by all supplied behavior rules. Execution
is bound behaviors whose every obligation executed divided by bound behaviors;
an executed check need not pass. Verification is verified behaviors divided
by bound behaviors. A zero denominator produces `null` in JSON and `n/a` in
text. Reports retain per-file checker results, including missing closure and
unrouted evidence; the explicitly supplied files do not establish that every
expected shard was supplied.

Exit codes are 0 when every behavior is verified, 1 for any violation, 2 for
any unbound, unexercised, or insufficient behavior without a violation, and 3
for invalid inputs or execution errors. Errors take precedence over verdicts.
The existing single-contract `check` behavior is unchanged.
