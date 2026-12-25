# Contract authoring patterns

## Boundaries and anti-patterns

Tract verifies **runtime behavior invariants** that survive refactoring: ordering, prohibitions,
async lineage, side effects, and cross-boundary value preservation. It does not replace unit tests.

| Concern | Where it belongs | Why |
| --- | --- | --- |
| Input/output fixture matrices (`expected == actual`, case lists) | **Native unit tests** (`go test`, Jest, pytest, xUnit) | Test runners already iterate tables exhaustively and enforce strict typed equality without duplicating case IDs into YAML. |
| Cross-step behavior invariants (`precedes`, `forbids`, `preserve`, `count`, `on_error`, `async_from`) | **`.tract.yaml` contract** | Contracts stay decoupled from test structure and implementation details (N:M), and separate violations (`FAIL`) from missing coverage (`INSUF`). |

Keep the recorder simple: **record raw facts at the behavior boundary, and never silently coerce
types.**

### Anti-pattern 1: Table-driven fixture comparison in YAML

**Symptom:** A contract named "every fixture call matches" compares `expected` and `observed`
payloads from a fixture table, using `count >= N` or duplicating fixture IDs in YAML to ensure no
case was dropped.

**Why it fails:** Duplicating a test's fixture list into `.tract.yaml` turns an N:M behavior contract
into a 1:1 mirror of one test file. Every renamed or added fixture breaks the contract, while native
table-driven assertions (`reflect.DeepEqual`, `strictEqual`, `assert ==`) already guarantee
exhaustive iteration and strict type checks for free.

**Do instead:** Keep the fixture table and I/O equality assertions in the unit test. Write a
`.tract.yaml` contract only for the behavioral rules exercised during those calls: for example,
that a cache hit forbids a provider request, or a no-op save preserves file bytes and `mtime`.

### Anti-pattern 2: Producer-computed verdicts

**Symptom:** The test or recorder computes a pass/fail boolean such as `request_matches: true` and
emits it as an event field, while the contract only checks
`assert: "field(call, request_matches) == true"`.

**Why it fails:** The producer becomes its own judge. Tract cannot detect a broken comparison or a
vacuous check if the verdict was pre-computed before reaching the evidence stream.

**Do instead:** Emit the raw boundary facts (actual values, state transitions, or booleans returned
by the application itself) and let the contract express the invariant (`preserve`, `assert`,
`count`).

### Anti-pattern 3: Silent type coercion in the recorder

**Symptom:** Instrumentation normalizes values before writing JSONL (for example,
`Number(value ?? 0)` or `value || ""`).

**Why it fails:** Coercion collapses absent fields, explicit `null`, `0`, `false`, `""`, and
numeric strings like `"42"` into fewer cases than the application actually produced. This violates
`tract-evidence/0.1` value fidelity and can turn a real `FAIL` or `INSUF` into a silent `PASS`.

**Do instead:** Serialize boundary values as observed:

- Omit keys that are absent; write JSON `null` only for explicit nulls.
- Preserve native JSON types (`42` vs. `"42"`, `false` vs. `null`).

### Tip: Guarding conditional dispatch without new syntax

If a contract dispatches `rules` on a discriminator event (such as `request.mode`), a scope that
drops that event can slip past conditional `when` branches while sibling scopes keep the contract
green. Guard it with existing unconditional invariants on the scope:

```yaml
invariants:
  - id: require_single_mode
    count: request.mode
    bound: "== 1"
  - id: known_mode_only
    assert: "field(request.mode, kind) in ['accept', 'reject']"
```

The first invariant fails a scope that never recorded the discriminator; the second fails one whose
discriminator is outside the dispatch table. Both use primitives the checker already has, so no new
syntax is needed.

## Choosing an event shape and a dialect

Two choices come up in every new contract: whether one observation is one event or several
(including one event per sample), and what belongs in a dialect. Both have a default that keeps
failures readable.

### One event with several fields, or one event per field

The rule `preserve` compares the named top-level keys of two events' data, so it works on one event
per side. Writing each field as its own event and comparing them with `facts` and `assert` also
works, and the two are not equivalent when a check fails.

`examples/patterns/preserve-vs-split/settings.tract.yaml` is the whole check:

```yaml
invariants:
  - id: save_preserves_settings
    preserve: [enabled, threshold]
    from: settings.before
    to: settings.after
```

```
$ tract check settings.tract.yaml settings.jsonl
FAIL save_preserves_settings: scope s: field "threshold" changed between "settings.before" and "settings.after" (5 -> 9)
exit=1

$ tract check settings.tract.yaml settings-missing.jsonl
INSUF save_preserves_settings: scope s: "settings.after" did not occur, preservation is unprovable
exit=2
```

`split.tract.yaml` records the same save as four events, one per field per phase, and compares them:

```yaml
facts:
  threshold_before: {from: settings.threshold.before, path: value}
  threshold_after: {from: settings.threshold.after, path: value}
invariants:
  - id: threshold_preserved
    assert: "threshold_before == threshold_after"
```

```
$ tract check split.tract.yaml split.jsonl
PASS enabled_preserved
FAIL threshold_preserved: scope s: assert "threshold_before == threshold_after" evaluated to false
exit=1

$ tract check split.tract.yaml split-missing.jsonl
PASS enabled_preserved
INSUF threshold_preserved: scope s: assert "threshold_before == threshold_after" could not be evaluated (missing or non-boolean data)
exit=2
```

The difference to notice is in the message, not the verdict. `preserve` says which field changed and
both observed values, because it compares field by field. `assert` says which expression was false;
the reader still has to open the evidence to learn the values. The split form also costs one fact and
one invariant per field, and a field that stops being recorded turns into `INSUF` per invariant
rather than one message.

Use `preserve` when the fields belong to one observation of one object and must not change between
two points. Split the events when the fields are produced by different code paths, or when a field
carries its own timestamp, because then a single event would claim the fields were read together
when they were not.

### Measured samples across a run

A UI check seldom observes one value. It opens a window, streams frames, and asks whether a
measurement stayed inside a bound the whole time. One event per sample keeps the raw measurement in
the evidence, and `min`, `max` and `sum` judge every occurrence of one event name.

`examples/patterns/sampled-measurements/jitter.tract.yaml` bounds the change in height between
frames in both directions:

```yaml
invariants:
  - id: height_jitter_within_2px
    assert: "abs(max(window.frame, height_delta)) <= 2 && abs(min(window.frame, height_delta)) <= 2"
```

```
$ tract check jitter.tract.yaml frames-ok.jsonl
PASS height_jitter_within_2px
exit=0

$ tract check jitter.tract.yaml frames-shrank.jsonl
FAIL height_jitter_within_2px: scope window.session: assert "abs(max(window.frame, height_delta)) <= 2 && abs(min(window.frame, height_delta)) <= 2" evaluated to false
exit=1

$ tract check jitter.tract.yaml frames-no-samples.jsonl
INSUF height_jitter_within_2px: scope window.session: assert "abs(max(window.frame, height_delta)) <= 2 && abs(min(window.frame, height_delta)) <= 2" could not be evaluated (missing or non-boolean data)
exit=2
```

Both extremes are needed. A height that collapses is a negative change, and bounding only the
maximum reads that run as healthy:

```
$ tract check max-only.tract.yaml frames-shrank.jsonl
PASS height_growth_within_2px
exit=0
```

The same frames fail under the two-sided rule. This is the commonest mistake in a sampled check,
because it fails in the silent direction: the bound looks stricter than it is.

An empty sample set is `unknown`, not zero. `min` and `max` have no identity element, so a run that
recorded no samples cannot satisfy or violate the bound, and the verdict is `INSUF`. That is also
why the contract needs no `count >= 1` guard: a frame that never arrived, or one whose field is
absent, already makes the assertion unprovable. `sum` differs on purpose — the empty set sums to
zero — so a total of nothing is judgeable while an extreme of nothing is not.

Do not pre-aggregate in the test. A driver that computes the minimum and maximum itself and emits
one summary event moves the decision into the producer: the evidence then shows a number whose
provenance nobody can check, the contract no longer says what was measured, and a mistake in the
aggregation is indistinguishable from a healthy run. Record one event per sample and let the
contract read the extremes.

### What belongs in a dialect

A dialect carries a domain constant: event names, timing and anchor conventions, or a combination of
primitives that spells out a convention once. `dialects/service.yaml` fixes the worker request and
response names in `rpc_lineage` for that reason. Built-in sugar may fix a domain constant or a
combination, and may not rename one kernel primitive.

A zero-parameter macro that hardcodes the event names of a single contract is the shape to avoid. It
reads like a rule about the caller's domain but checks another contract's events.

```yaml
# local/local.yaml
sugar_primitives:
  save_is_quiet:
    desugar_to: forbids
    params: {}
    template:
      forbids: [settings.after.error]
```

A second contract in another scope can use it and get a verdict about the wrong events:

```
$ tract check order-macro.tract.yaml error.jsonl --dialect-dir local
FAIL order_is_quiet: scope s: forbidden event "settings.after.error" present
exit=1
```

The rule id says `order`, the event it names is `settings.after.error`. Nothing in the output shows
which contract the macro came from, and in the passing case there is no output at all.

Write the primitive in the contract when only that contract uses it, where the event names are
visible next to the rule id:

```yaml
invariants:
  - id: save_is_quiet
    when: "exists(settings.after)"
    forbids: [settings.after.error]
```

Abstract into a dialect once a second contract needs the same names, and only then: the names become
one decision instead of two, which is the point of the file. Sugar is expanded under `invariants:`
only, so a rule stays in `rules:` with kernel primitives.
